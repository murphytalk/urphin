package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	databackend "github.com/murphytalk/urphin/data/backend"
	c "github.com/murphytalk/urphin/internal"
	mktdata "github.com/murphytalk/urphin/internal/marketdata"
	"github.com/murphytalk/urphin/internal/theme"
	"github.com/murphytalk/urphin/shared/fin"
	"github.com/murphytalk/urphin/tui/setup"
)

type posTestBackend struct {
	txTestBackend
	symbols     []string
	positions   map[string]databackend.Position
	classes     []c.AssetClass
	brokers     []*string
	symbolCalls int
	err         error
}

func (b *posTestBackend) GetAssetsWithPositions(_ context.Context, broker *string, classes []c.AssetClass) ([]string, error) {
	b.symbolCalls++
	b.brokers = append(b.brokers, broker)
	b.classes = classes
	return b.symbols, b.err
}
func (b *posTestBackend) CalculatePositionAndVWAP(_ context.Context, broker *string, symbol string) (databackend.PositionWithAssetRatio, error) {
	b.brokers = append(b.brokers, broker)
	return databackend.PositionWithAssetRatio{Pos: b.positions[symbol]}, b.err
}

func posPrices(prices map[string]float64) GetLastPrice {
	return func(context.Context, []string) (map[string]float64, error) { return prices, nil }
}

func TestPosFiltersSortsAndPreservesUpstreamCalculations(t *testing.T) {
	b := &posTestBackend{
		symbols: []string{"ZZZ", "DUST", "KND", "CTXS", "SHORT", "AAA", "ZERO"},
		positions: map[string]databackend.Position{
			"ZZZ":   {Sym: "ZZZ", Ccy: "USD", Shares: 10, VWAP: 100, AvgCost: 90, Liquidated: -900, TotalFee: 5},
			"AAA":   {Sym: "AAA", Ccy: "JPY", Shares: 2, VWAP: 10, AvgCost: 10, Liquidated: -20},
			"SHORT": {Sym: "SHORT", Ccy: "USD", Shares: -2, Liquidated: 30},
			"DUST":  {Sym: "DUST", Shares: -1e-3},
		},
	}
	app := &setup.AppCtx{Db: b, GetLastPrice: func(_ context.Context, symbols []string) (map[string]float64, error) {
		if !reflect.DeepEqual(symbols, []string{"ZZZ", "SHORT", "AAA"}) {
			t.Fatalf("quoted excluded holdings: %v", symbols)
		}
		return map[string]float64{"ZZZ": 120, "AAA": 12, "SHORT": 10}, nil
	}}
	output, err := RunCmd(context.Background(), app, "POS", map[string]string{"broker": "B1"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var rows []positionResult
	if err := json.Unmarshal([]byte(output), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].Sym != "AAA" || rows[1].Sym != "SHORT" || rows[2].Sym != "ZZZ" {
		t.Fatalf("rows = %+v", rows)
	}
	if got := rows[2]; got.MarketValue != 1200 || got.MarketProfit != 195 || got.TotalProfit != 300 || got.AdjustedCost != nil || got.OtherProfit != nil {
		t.Fatalf("upstream valuation = %+v", got)
	}
	if got := rows[1]; got.MarketValue != -20 || got.TotalProfit != 10 {
		t.Fatalf("short valuation = %+v", got)
	}
	if !reflect.DeepEqual(b.classes, []c.AssetClass{c.AssetClassStock, c.AssetClassETF}) {
		t.Fatalf("asset classes = %v", b.classes)
	}
	for _, broker := range b.brokers {
		if broker == nil || *broker != "B1" {
			t.Fatalf("lost broker filter: %v", broker)
		}
	}
}

func TestPosTickerBypassesSymbolScan(t *testing.T) {
	b := &posTestBackend{positions: map[string]databackend.Position{"AAA": {Sym: "AAA", Ccy: "USD", Shares: 1}}}
	_, _, err := (&PosCmd{}).positions(context.Background(), &setup.AppCtx{Db: b, GetLastPrice: posPrices(map[string]float64{"AAA": 15})}, map[string]string{"ticker": "AAA"})
	if err != nil || b.symbolCalls != 0 || len(b.brokers) != 1 || b.brokers[0] != nil {
		t.Fatalf("ticker lookup: %+v, %v", b, err)
	}
}

func TestPosEmptyAndErrorResults(t *testing.T) {
	empty, err := RunCmd(context.Background(), &setup.AppCtx{Db: &posTestBackend{}}, "POS", nil, true)
	if err != nil || empty != "[]" {
		t.Fatalf("empty = %q, %v", empty, err)
	}
	boom := errors.New("backend failed")
	for _, args := range []map[string]string{nil, {"ticker": "AAA"}} {
		output, err := RunCmd(context.Background(), &setup.AppCtx{Db: &posTestBackend{err: boom}}, "POS", args, true)
		if !errors.Is(err, boom) || output != "" {
			t.Fatalf("partial output %q, error %v", output, err)
		}
	}
	for _, args := range []map[string]string{{"ccy": "USD"}, {"date": "20260101"}} {
		if _, _, err := (&PosCmd{}).positions(context.Background(), nil, args); err == nil {
			t.Fatalf("accepted invalid args %v", args)
		}
	}
}

func TestPosRejectsMissingOrInvalidPrices(t *testing.T) {
	for _, price := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		t.Run("invalid", func(t *testing.T) {
			if _, err := positionPrices(context.Background(), &setup.AppCtx{GetLastPrice: posPrices(map[string]float64{"AAA": price})}, []string{"AAA", "MISSING"}); err == nil {
				t.Fatal("invalid quote became numeric valuation")
			}
		})
	}
	t.Run("missing", func(t *testing.T) {
		if _, err := positionPrices(context.Background(), &setup.AppCtx{GetLastPrice: posPrices(map[string]float64{"AAA": 1})}, []string{"MISSING"}); err == nil {
			t.Fatal("missing quote became zero")
		}
	})
	t.Run("provider error", func(t *testing.T) {
		boom := errors.New("quote provider failed")
		if _, err := positionPrices(context.Background(), &setup.AppCtx{GetLastPrice: func(context.Context, []string) (map[string]float64, error) { return nil, boom }}, []string{"AAA"}); !errors.Is(err, boom) {
			t.Fatalf("price error = %v", err)
		}
	})
}

type posMarketData struct {
	mktdata.MktData
	prices       map[string]float64
	subscribeErr error
	subscribed   chan struct{}
}

func (m *posMarketData) LatestPrice(symbol string) (float64, bool) {
	price, ok := m.prices[symbol]
	return price, ok
}
func (m *posMarketData) Subscribe(symbols []string) (*mktdata.Subscription, error) {
	if m.subscribeErr != nil {
		return nil, m.subscribeErr
	}
	sub, err := m.MktData.Subscribe(symbols)
	if m.subscribed != nil {
		close(m.subscribed)
	}
	return sub, err
}

func TestPosUsesTUIMarketDataAndCancelsMissingQuoteWait(t *testing.T) {
	market := &posMarketData{prices: map[string]float64{"AAA": 25}}
	prices, err := positionPrices(context.Background(), &setup.AppCtx{MktData: market}, []string{"AAA"})
	if err != nil || prices["AAA"] != 25 {
		t.Fatalf("TUI cache: %v, %v", prices, err)
	}
	boom := errors.New("subscription rejected")
	market.subscribeErr = boom
	if _, err := positionPrices(context.Background(), &setup.AppCtx{MktData: market}, []string{"MISSING"}); !errors.Is(err, boom) {
		t.Fatalf("subscribe error = %v", err)
	}
	service := mktdata.NewMktData()
	defer service.Stop()
	market = &posMarketData{MktData: service, subscribed: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	go func() { <-market.subscribed; cancel() }()
	if _, err := positionPrices(ctx, &setup.AppCtx{MktData: market}, []string{"MISSING"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel error = %v", err)
	}
}

func TestPosInteractiveTableMatchesUpstreamColumnsAndFormatting(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	b := &posTestBackend{symbols: []string{"AAA", "BBB"}, positions: map[string]databackend.Position{
		"AAA": {Sym: "AAA", Ccy: "JPY", Shares: 2, VWAP: 1000, AvgCost: 990, Liquidated: -1980, TotalFee: 5},
		"BBB": {Sym: "BBB", Ccy: "HKD", Shares: 2, VWAP: 10, AvgCost: 10, Liquidated: -20},
	}}
	result, err := RunTUI(context.Background(), &setup.AppCtx{Db: b, GetLastPrice: posPrices(map[string]float64{"AAA": 1200, "BBB": 5}), Styles: theme.BuildStyles(theme.Default(), "")}, "POS", nil)
	if err != nil || result.Table == nil || result.Content != positionTitle {
		t.Fatalf("TUI result = %+v, %v", result, err)
	}
	brokered, err := RunTUI(context.Background(), &setup.AppCtx{Db: b, GetLastPrice: posPrices(map[string]float64{"AAA": 1200, "BBB": 5}), Styles: theme.BuildStyles(theme.Default(), "")}, "POS", map[string]string{"broker": "IB"})
	if err != nil || brokered.Table == nil || brokered.Content != "Broker: IB" {
		t.Fatalf("brokered TUI result = %+v, %v", brokered, err)
	}
	view := result.Table.View()
	plain := ansi.Strip(view)
	previous := -1
	for _, header := range []string{"Symbol", "VWAP", "Avg Cost", "Price", "Shares", "Liquidated", "Fee", "Mkt Value", "Profit In Mkt", "Total Profit"} {
		index := strings.Index(plain, header)
		if index <= previous {
			t.Fatalf("missing or reordered header %q: %s", header, plain)
		}
		previous = index
	}
	for _, want := range []string{"¥1,000.00", "¥990.00", "¥-1,980.00", "2,400.00", "395.00", "420.00", "$10.00", "-10.00"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q: %s", want, plain)
		}
	}
	if strings.Contains(plain, "│ Total ") {
		t.Fatal("POS must not add a cross-currency total")
	}
	var first, second string
	for _, line := range strings.Split(view, "\n") {
		if strings.Contains(ansi.Strip(line), "AAA") {
			first = line
		}
		if strings.Contains(ansi.Strip(line), "BBB") {
			second = line
		}
	}
	if first == "" || second == "" || !strings.Contains(first, "48;") || !strings.Contains(second, "48;") {
		t.Fatal("position rows lost alternating backgrounds")
	}
}

func TestPosFileBackendFiltersStockAndETF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "positions.yaml")
	input := `tx:
  Stock:
    USD:
      - 'B1,AAA,2026-01-01 00:00:00,BUY,10,2,1'
      - 'B2,AAA,2026-01-02 00:00:00,BUY,20,3,0'
  ETF:
    JPY:
      - 'B1,BBB,2026-01-01 00:00:00,BUY,20,4,0'
  Bond:
    USD:
      - 'B1,BOND,2026-01-01 00:00:00,BUY,10,2,0'
`
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	backend, err := databackend.NewFileBackend(path)
	if err != nil {
		t.Fatal(err)
	}
	rows, _, err := (&PosCmd{}).positions(context.Background(), &setup.AppCtx{Db: backend, GetLastPrice: posPrices(map[string]float64{"AAA": 15, "BBB": 25})}, map[string]string{"broker": "B1"})
	if err != nil || len(rows) != 2 || rows[0].Sym != "BBB" || rows[1].Shares != 2 || rows[1].VWAP != 10.5 || rows[1].MarketProfit != 8 {
		t.Fatalf("file positions = %+v, %v", rows, err)
	}
}

type posQuoteFeed struct{}

func (*posQuoteFeed) Start(context.Context) error                     { return nil }
func (*posQuoteFeed) Stop() error                                     { return nil }
func (*posQuoteFeed) SetSymbols(context.Context, []string, int) error { return nil }
func (*posQuoteFeed) SetQuoteUpdates(chan<- c.QuoteUpdate)            {}
func (*posQuoteFeed) Snapshot(context.Context, bool) ([]c.QuoteUpdate, error) {
	return []c.QuoteUpdate{c.NewQuoteUpdate(c.AssetQuote{Symbol: "BBB", QuoteSource: c.QuoteSourceYahoo, Class: c.AssetClassStock, QuotePrice: c.QuotePrice{Price: 30}}, 0, 0)}, nil
}

func TestPosFetchesMissingTUIQuoteThroughExistingService(t *testing.T) {
	service := mktdata.NewMktData()
	service.RegisterMktDataFeed(c.QuoteSourceYahoo, &posQuoteFeed{})
	if err := service.Start(mktdata.MktDataConfig{CachePath: filepath.Join(t.TempDir(), "cache.json"), Cfg: &c.Config{App: c.AppCfg{MktDataFeed: c.QuoteSourceYahoo}}}); err != nil {
		t.Fatal(err)
	}
	defer service.Stop()
	market := &posMarketData{MktData: service, prices: map[string]float64{"AAA": 25}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	prices, err := positionPrices(ctx, &setup.AppCtx{MktData: market}, []string{"AAA", "BBB"})
	if err != nil || prices["AAA"] != 25 || prices["BBB"] != 30 {
		t.Fatalf("subscribed prices = %v, %v", prices, err)
	}
}

type posOtherProfit map[string]float64

func (posOtherProfit) Name() string                   { return "Bonus" }
func (p posOtherProfit) Profit(ticker string) float64 { return p[ticker] }

type posZeroQuoteFeed struct{ symbol string }

func (*posZeroQuoteFeed) Start(context.Context) error                     { return nil }
func (*posZeroQuoteFeed) Stop() error                                     { return nil }
func (*posZeroQuoteFeed) SetSymbols(context.Context, []string, int) error { return nil }
func (*posZeroQuoteFeed) SetQuoteUpdates(chan<- c.QuoteUpdate)            {}
func (f *posZeroQuoteFeed) Snapshot(context.Context, bool) ([]c.QuoteUpdate, error) {
	return []c.QuoteUpdate{c.NewQuoteUpdate(c.AssetQuote{Symbol: f.symbol, QuoteSource: c.QuoteSourceYahoo, Class: c.AssetClassStock}, 0, 0)}, nil
}

type posNegativeFuturesFeed struct{ symbol string }

func (*posNegativeFuturesFeed) Start(context.Context) error                     { return nil }
func (*posNegativeFuturesFeed) Stop() error                                     { return nil }
func (*posNegativeFuturesFeed) SetSymbols(context.Context, []string, int) error { return nil }
func (*posNegativeFuturesFeed) SetQuoteUpdates(chan<- c.QuoteUpdate)            {}
func (f *posNegativeFuturesFeed) Snapshot(context.Context, bool) ([]c.QuoteUpdate, error) {
	return []c.QuoteUpdate{c.NewQuoteUpdate(c.AssetQuote{Symbol: f.symbol, QuoteSource: c.QuoteSourceYahoo, Class: c.AssetClassFutures, QuotePrice: c.QuotePrice{Price: -5}}, 0, 0)}, nil
}

func TestFetchPositionPricesRejectsUnusableQuotes(t *testing.T) {
	t.Run("one-shot lookup drops unusable prices", func(t *testing.T) {
		prices, err := fetchPositionPrices(context.Background(), &setup.AppCtx{
			GetLastPrice: posPrices(map[string]float64{"AAA": 0, "BBB": 5}),
		}, []string{"AAA", "BBB"})
		if err != nil {
			t.Fatal(err)
		}
		if _, exists := prices["AAA"]; exists || prices["BBB"] != 5 {
			t.Fatalf("prices = %v, want only usable BBB", prices)
		}
	})
	t.Run("cached unusable price is not trusted", func(t *testing.T) {
		boom := errors.New("subscription rejected")
		market := &posMarketData{prices: map[string]float64{"AAA": 0}, subscribeErr: boom}
		if _, err := fetchPositionPrices(context.Background(), &setup.AppCtx{MktData: market}, []string{"AAA"}); !errors.Is(err, boom) {
			t.Fatalf("cached zero price skipped the subscription: %v", err)
		}
	})
	t.Run("streamed metadata-only quote fails fast", func(t *testing.T) {
		service := mktdata.NewMktData()
		service.RegisterMktDataFeed(c.QuoteSourceYahoo, &posZeroQuoteFeed{symbol: "BBB"})
		if err := service.Start(mktdata.MktDataConfig{CachePath: filepath.Join(t.TempDir(), "cache.json"), Cfg: &c.Config{App: c.AppCfg{MktDataFeed: c.QuoteSourceYahoo}}}); err != nil {
			t.Fatal(err)
		}
		defer service.Stop()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		started := time.Now()
		_, err := fetchPositionPrices(ctx, &setup.AppCtx{MktData: &posMarketData{MktData: service}}, []string{"BBB"})
		if err == nil || !strings.Contains(err.Error(), "no usable price for [BBB]") {
			t.Fatalf("metadata-only quote error = %v", err)
		}
		if errors.Is(err, context.DeadlineExceeded) || time.Since(started) > time.Second {
			t.Fatalf("unusable quote waited for the timeout: %v", err)
		}
	})
	t.Run("streamed negative futures quote is rejected like a cached one", func(t *testing.T) {
		service := mktdata.NewMktData()
		service.RegisterMktDataFeed(c.QuoteSourceYahoo, &posNegativeFuturesFeed{symbol: "ES"})
		if err := service.Start(mktdata.MktDataConfig{CachePath: filepath.Join(t.TempDir(), "cache.json"), Cfg: &c.Config{App: c.AppCfg{MktDataFeed: c.QuoteSourceYahoo}}}); err != nil {
			t.Fatal(err)
		}
		defer service.Stop()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := fetchPositionPrices(ctx, &setup.AppCtx{MktData: &posMarketData{MktData: service}}, []string{"ES"})
		if err == nil || !strings.Contains(err.Error(), "no usable price for [ES]") {
			t.Fatalf("streamed negative futures quote error = %v", err)
		}
	})
}

func TestPosOtherProfitControlsColumnsAndValuation(t *testing.T) {
	backend := &posTestBackend{symbols: []string{"AAA"}, positions: map[string]databackend.Position{
		"AAA": {Sym: "AAA", Ccy: "USD", Shares: 10, VWAP: 100, AvgCost: 90, Liquidated: -900, TotalFee: 5},
	}}
	app := &setup.AppCtx{Db: backend, GetLastPrice: posPrices(map[string]float64{"AAA": 120}), Styles: theme.BuildStyles(theme.Default(), "")}
	for _, profit := range []float64{30, 0, -30} {
		t.Run(fmt.Sprint(profit), func(t *testing.T) {
			loads := 0
			cmd := &PosCmd{LoadOtherProfit: func(_ context.Context, db databackend.DataBackend) (fin.OtherProfit, error) {
				loads++
				if db != backend {
					t.Fatal("provider received wrong backend")
				}
				return posOtherProfit{"AAA": profit}, nil
			}}
			output, err := cmd.Execute(context.Background(), app, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			var rows []positionResult
			if err := json.Unmarshal([]byte(output), &rows); err != nil {
				t.Fatal(err)
			}
			if loads != 1 || len(rows) != 1 {
				t.Fatalf("loads %d, rows %+v", loads, rows)
			}
			row := rows[0]
			if row.AdjustedCost == nil || *row.AdjustedCost != 90-profit/10 || row.OtherProfit == nil || *row.OtherProfit != profit || row.TotalProfit != 300+profit || row.MarketProfit != 195 {
				t.Fatalf("generic profit valuation = %+v", row)
			}
			result, err := cmd.ExecuteTUI(context.Background(), app, nil)
			if err != nil {
				t.Fatal(err)
			}
			view := ansi.Strip(result.Table.View())
			adjusted, price := strings.Index(view, "Cost(+Bonus)"), strings.Index(view, "Price")
			if adjusted < strings.Index(view, "Avg Cost") || adjusted >= price || strings.Count(view, "Bonus") != 2 {
				t.Fatalf("provider name did not control headers: %s", view)
			}
		})
	}
}

func TestPosWithoutOtherProfitHidesExtraColumnsAndJSONFields(t *testing.T) {
	backend := &posTestBackend{symbols: []string{"AAA"}, positions: map[string]databackend.Position{"AAA": {Sym: "AAA", Shares: 10, AvgCost: 90}}}
	app := &setup.AppCtx{Db: backend, GetLastPrice: posPrices(map[string]float64{"AAA": 120}), Styles: theme.BuildStyles(theme.Default(), "")}
	for _, cmd := range []*PosCmd{{}, {LoadOtherProfit: func(context.Context, databackend.DataBackend) (fin.OtherProfit, error) { return nil, nil }}} {
		output, err := cmd.Execute(context.Background(), app, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(output, "adjusted_cost") || strings.Contains(output, "other_profit") {
			t.Fatalf("unavailable profit leaked into JSON: %s", output)
		}
		result, err := cmd.ExecuteTUI(context.Background(), app, nil)
		if err != nil {
			t.Fatal(err)
		}
		view := ansi.Strip(result.Table.View())
		if strings.Contains(view, "Cost(+") {
			t.Fatalf("unavailable adjusted cost displayed: %s", view)
		}
		for _, line := range strings.Split(view, "\n") {
			if strings.Contains(line, "Symbol") && strings.Count(line, "┃") != 11 {
				t.Fatalf("expected ten columns without provider: %s", line)
			}
		}
	}
}

func TestPosPropagatesOtherProfitLoadError(t *testing.T) {
	boom := errors.New("profit source failed")
	cmd := &PosCmd{LoadOtherProfit: func(context.Context, databackend.DataBackend) (fin.OtherProfit, error) { return nil, boom }}
	if output, err := cmd.Execute(context.Background(), &setup.AppCtx{Db: &posTestBackend{}}, nil, true); output != "" || !errors.Is(err, boom) {
		t.Fatalf("profit source error became partial output: %q, %v", output, err)
	}
}
