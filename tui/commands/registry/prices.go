package registry

import (
	"context"
	"fmt"
	"slices"
	"time"

	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/tui/setup"
)

func PositionPrices(ctx context.Context, app *setup.AppCtx, symbols []string) (map[string]float64, error) {
	prices, err := FetchPositionPrices(ctx, app, symbols)
	if err != nil {
		return nil, err
	}
	for _, symbol := range symbols {
		if !c.UsablePrice(prices[symbol]) {
			return nil, fmt.Errorf("no valid price returned for %q", symbol)
		}
	}
	return prices, nil
}

func FetchPositionPrices(ctx context.Context, app *setup.AppCtx, symbols []string) (map[string]float64, error) {
	if app.GetLastPrice != nil {
		prices, err := app.GetLastPrice(ctx, symbols)
		if err != nil {
			return prices, err
		}
		usable := make(map[string]float64, len(prices))
		for symbol, price := range prices {
			if c.UsablePrice(price) {
				usable[symbol] = price
			}
		}
		return usable, ctx.Err()
	}
	prices := make(map[string]float64, len(symbols))
	if app.MktData == nil {
		return nil, fmt.Errorf("market data is not configured")
	}
	missing := make([]string, 0, len(symbols))
	pending := make(map[string]struct{}, len(symbols))
	for _, symbol := range symbols {
		if price, ok := app.MktData.LatestPrice(symbol); ok && c.UsablePrice(price) {
			prices[symbol] = price
			continue
		}
		if _, queued := pending[symbol]; !queued {
			missing = append(missing, symbol)
			pending[symbol] = struct{}{}
		}
	}
	if len(pending) > 0 {
		subscription, err := app.MktData.Subscribe(missing)
		if err != nil {
			return nil, fmt.Errorf("subscribe to prices: %w", err)
		}
		defer subscription.Close()
		waitCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		var unusable []string
		for len(pending) > 0 {
			select {
			case <-waitCtx.Done():
				return prices, fmt.Errorf("wait for prices: %w", waitCtx.Err())
			case quote, ok := <-subscription.Updates():
				if !ok {
					return nil, fmt.Errorf("price subscription closed before all quotes arrived")
				}
				if _, wanted := pending[quote.Symbol]; !wanted {
					continue
				}
				// The first update for a symbol decides it: a metadata-only or
				// zero-priced quote ends the wait with an explicit error instead
				// of hanging until the 30s timeout. Commands use the classless
				// rule so cached, one-shot, and streamed prices agree.
				delete(pending, quote.Symbol)
				if quote.QuotePrice != nil && c.UsablePrice(quote.QuotePrice.Price) {
					prices[quote.Symbol] = quote.QuotePrice.Price
				} else {
					unusable = append(unusable, quote.Symbol)
				}
			}
		}
		if len(unusable) > 0 {
			slices.Sort(unusable)
			return prices, fmt.Errorf("no usable price for %v", unusable)
		}
	}
	return prices, ctx.Err()
}
