package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/evertras/bubble-table/table"
	databackend "github.com/murphytalk/urphin/data/backend"
	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/theme"
	u "github.com/murphytalk/urphin/internal/util"
	"github.com/murphytalk/urphin/shared/fin"
	"github.com/murphytalk/urphin/tui/setup"
)

type PosCmd struct {
	LoadOtherProfit func(context.Context, databackend.DataBackend) (fin.OtherProfit, error)
}

type positionResult struct {
	databackend.Position
	Price        float64  `json:"price"`
	AdjustedCost *float64 `json:"adjusted_cost,omitempty"`
	MarketValue  float64  `json:"market_value"`
	MarketProfit float64  `json:"market_profit"`
	OtherProfit  *float64 `json:"other_profit,omitempty"`
	TotalProfit  float64  `json:"total_profit"`
}

const positionTitle = "Stock and ETF Positions"

func (*PosCmd) Name() string { return "POS" }

func (cmd *PosCmd) Execute(ctx context.Context, app *setup.AppCtx, args map[string]string, jsonOutput bool) (string, error) {
	rows, otherProfit, err := cmd.positions(ctx, app, args)
	if err != nil {
		return "", err
	}
	if jsonOutput {
		encoded, err := json.Marshal(rows)
		if err != nil {
			return "", fmt.Errorf("marshal POS positions: %w", err)
		}
		return string(encoded), nil
	}
	return positionTitle + "\n" + newPositionTable(rows, app.Styles, otherProfit).View(), nil
}

func (cmd *PosCmd) ExecuteTUI(ctx context.Context, app *setup.AppCtx, args map[string]string) (TUIResult, error) {
	rows, otherProfit, err := cmd.positions(ctx, app, args)
	if err != nil {
		return TUIResult{}, err
	}
	model := newPositionTable(rows, app.Styles, otherProfit)
	return TUIResult{Content: positionTitle, Table: &model}, nil
}

func (cmd *PosCmd) positions(ctx context.Context, app *setup.AppCtx, args map[string]string) ([]positionResult, fin.OtherProfit, error) {
	for key := range args {
		if key != "broker" && key != "ticker" {
			return nil, nil, fmt.Errorf("unexpected POS argument %q", key)
		}
	}
	parsed, err := parseTxArgs(args)
	if err != nil {
		return nil, nil, fmt.Errorf("parse POS arguments: %w", err)
	}
	var symbols []string
	if parsed.ticker != nil {
		symbols = []string{*parsed.ticker}
	} else {
		symbols, err = app.Db.GetAssetsWithPositions(ctx, parsed.broker, []c.AssetClass{c.AssetClassStock, c.AssetClassETF})
		if err != nil {
			return nil, nil, fmt.Errorf("get POS symbols: %w", err)
		}
	}
	positions := make([]databackend.Position, 0, len(symbols))
	tickers := make([]string, 0, len(symbols))
	for _, symbol := range symbols {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		// Match upstream's retired-symbol exclusions.
		if symbol == "KND" || symbol == "CTXS" {
			continue
		}
		position, err := app.Db.CalculatePositionAndVWAP(ctx, parsed.broker, symbol)
		if err != nil {
			return nil, nil, fmt.Errorf("get POS position %q: %w", symbol, err)
		}
		if math.Abs(position.Pos.Shares) <= 1e-3 {
			continue
		}
		positions = append(positions, position.Pos)
		tickers = append(tickers, symbol)
	}
	rows := make([]positionResult, 0, len(positions))
	var otherProfit fin.OtherProfit
	if cmd.LoadOtherProfit != nil {
		otherProfit, err = cmd.LoadOtherProfit(ctx, app.Db)
		if err != nil {
			return nil, nil, fmt.Errorf("load POS other profit: %w", err)
		}
	}
	if len(positions) == 0 {
		return rows, otherProfit, nil
	}
	prices, err := positionPrices(ctx, app, tickers)
	if err != nil {
		return nil, nil, fmt.Errorf("POS prices: %w", err)
	}
	for _, position := range positions {
		price := prices[position.Sym]
		marketValue := position.Shares * price
		row := positionResult{
			Position: position, Price: price,
			MarketValue: marketValue,
			// Preserve upstream fee treatment.
			MarketProfit: marketValue - position.VWAP*position.Shares - position.TotalFee,
			TotalProfit:  marketValue + position.Liquidated,
		}
		if otherProfit != nil {
			profit := otherProfit.Profit(position.Sym)
			adjustedCost := position.AvgCost - profit/position.Shares
			row.OtherProfit, row.AdjustedCost = &profit, &adjustedCost
			row.TotalProfit += profit
		}
		rows = append(rows, row)
	}

	slices.SortStableFunc(rows, func(a, b positionResult) int {
		if order := strings.Compare(a.Ccy, b.Ccy); order != 0 {
			return order
		}
		return strings.Compare(a.Sym, b.Sym)
	})
	return rows, otherProfit, nil
}

func positionPrices(ctx context.Context, app *setup.AppCtx, symbols []string) (map[string]float64, error) {
	prices, err := fetchPositionPrices(ctx, app, symbols)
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

func fetchPositionPrices(ctx context.Context, app *setup.AppCtx, symbols []string) (map[string]float64, error) {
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

func newPositionTable(positions []positionResult, styles theme.Styles, otherProfit fin.OtherProfit) table.Model {
	keys := []string{"symbol", "vwap", "average", "price", "shares", "liquidated", "fee", "market", "market_profit", "total_profit"}
	headers := []string{"Symbol", "VWAP", "Avg Cost", "Price", "Shares", "Liquidated", "Fee", "Mkt Value", "Profit In Mkt", "Total Profit"}
	if otherProfit != nil {
		keys = slices.Insert(keys, 3, "adjusted")
		headers = slices.Insert(headers, 3, "Cost(+"+otherProfit.Name()+")")
		keys = slices.Insert(keys, len(keys)-1, "other_profit")
		headers = slices.Insert(headers, len(headers)-1, otherProfit.Name())
	}
	widths := make(map[string]int, len(keys))
	rows := make([]table.Row, 0, len(positions))
	for _, position := range positions {
		prefix := ""
		symbolStyle := lipgloss.NewStyle()
		switch position.Ccy {
		case "JPY":
			prefix, symbolStyle = "¥", styles.Gain
		case "HKD":
			prefix, symbolStyle = "$", styles.Series[1]
		case "CNY":
			prefix, symbolStyle = "¥", styles.Series[3]
		}
		number := func(value float64) string { return u.ConvertFloatToStringWithThousandsSeparator(value, false) }
		cost := func(value float64) any { return table.NewStyledCell(prefix+number(value), symbolStyle) }
		profitStyle := styles.Loss
		if position.TotalProfit > 0 {
			profitStyle = styles.Gain
		}
		data := table.RowData{
			"symbol": table.NewStyledCell(position.Sym, symbolStyle),
			"vwap":   cost(position.VWAP), "average": cost(position.AvgCost),
			"price": number(position.Price), "shares": number(position.Shares),
			"liquidated": cost(position.Liquidated), "fee": cost(position.TotalFee),
			"market": number(position.MarketValue), "market_profit": number(position.MarketProfit),
			"total_profit": table.NewStyledCell(number(position.TotalProfit), profitStyle),
		}
		if otherProfit != nil {
			data["adjusted"] = cost(*position.AdjustedCost)
			data["other_profit"] = number(*position.OtherProfit)
		}
		for key, value := range data {
			if cell, ok := value.(table.StyledCell); ok {
				value = cell.Data
			}
			widths[key] = max(widths[key], lipgloss.Width(fmt.Sprint(value)))
		}
		rows = append(rows, table.NewRow(data))
	}
	columns := make([]table.Column, 0, len(keys))
	for i, key := range keys {
		style := lipgloss.NewStyle().Padding(0, 1)
		if i == 0 {
			style = style.Align(lipgloss.Left)
		}
		columns = append(columns, table.NewColumn(key, headers[i], max(widths[key], lipgloss.Width(headers[i]))+2).WithStyle(style))
	}
	return table.New(columns).WithRows(rows).
		WithRowStyleFunc(func(input table.RowStyleFuncInput) lipgloss.Style {
			if input.Index%2 == 0 {
				return styles.Selected
			}
			return styles.Popup
		}).WithRowBorder(true).
		WithBaseStyle(lipgloss.NewStyle().Align(lipgloss.Right).Foreground(styles.TextColor)).
		WithBorderForeground(styles.MutedColor).HeaderStyle(styles.Accent.Bold(true)).Focused(true)
}
