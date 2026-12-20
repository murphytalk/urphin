package commands

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	databackend "github.com/murphytalk/urphin/data/backend"
	c "github.com/murphytalk/urphin/internal"
	mktdata "github.com/murphytalk/urphin/internal/marketdata"
	"github.com/murphytalk/urphin/tui/setup"
)

type watchTestBackend struct {
	watchlists       []databackend.Watchlist
	shares           map[string]float64
	watchlistErr     error
	positionErr      error
	positionErrSym   string
	watchlistCalls   int
	positionCalls    []string
	lastPortfolio    *string
	lastBrokerWasNil bool
}

func (b *watchTestBackend) GetEquityTx(context.Context, *string, *string, *string, *time.Time, []c.AssetClass) ([]databackend.Tx, error) {
	return nil, nil
}

func (b *watchTestBackend) GetAssetsWithPositions(context.Context, *string, []c.AssetClass) ([]string, error) {
	return nil, nil
}

func (b *watchTestBackend) CalculatePositionAndVWAP(_ context.Context, broker *string, symbol string) (databackend.PositionWithAssetRatio, error) {
	b.positionCalls = append(b.positionCalls, symbol)
	b.lastBrokerWasNil = broker == nil
	if symbol == b.positionErrSym && b.positionErr != nil {
		return databackend.PositionWithAssetRatio{}, b.positionErr
	}
	return databackend.PositionWithAssetRatio{Pos: databackend.Position{Sym: symbol, Shares: b.shares[symbol]}}, nil
}

func (b *watchTestBackend) GetWatchList(_ context.Context, name *string) ([]databackend.Watchlist, error) {
	b.watchlistCalls++
	b.lastPortfolio = name
	if b.watchlistErr != nil {
		return nil, b.watchlistErr
	}
	if name == nil {
		return b.watchlists, nil
	}
	for _, watchlist := range b.watchlists {
		if watchlist.Name == *name {
			return []databackend.Watchlist{watchlist}, nil
		}
	}
	return []databackend.Watchlist{}, nil
}

func (b *watchTestBackend) Close(context.Context) error {
	return nil
}

func TestWatchCommandPreservesBackendOrder(t *testing.T) {
	backend := &watchTestBackend{
		shares: map[string]float64{"AAPL": 2, "GOOG": 3, "MSFT": 4},
		watchlists: []databackend.Watchlist{
			{Name: "Beta", Tickers: []string{"MSFT", "AAPL"}},
			{Name: "Alpha", Tickers: []string{"GOOG", "AAPL"}},
		},
	}
	var requestedTickers []string
	requestCount := 0
	output, err := executeWatchWithPriceForTest(t, backend, map[string]string{}, true, func(_ context.Context, tickers []string) (map[string]float64, error) {
		requestCount++
		requestedTickers = append([]string(nil), tickers...)
		return map[string]float64{"AAPL": 10, "GOOG": 20, "MSFT": 30}, nil
	})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if requestCount != 1 {
		t.Errorf("last-price requests = %d, want 1", requestCount)
	}
	if !reflect.DeepEqual(requestedTickers, []string{"AAPL", "GOOG", "MSFT"}) {
		t.Errorf("requested tickers = %v, want [AAPL GOOG MSFT]", requestedTickers)
	}
	want := map[string]watchlistResult{
		"Alpha": {
			MarketValue: 80,
			Positions: []watchPosition{
				{PositionWithAssetRatio: databackend.PositionWithAssetRatio{Pos: databackend.Position{Sym: "GOOG", Shares: 3}}, MarketValue: 60},
				{PositionWithAssetRatio: databackend.PositionWithAssetRatio{Pos: databackend.Position{Sym: "AAPL", Shares: 2}}, MarketValue: 20},
			},
		},
		"Beta": {
			MarketValue: 140,
			Positions: []watchPosition{
				{PositionWithAssetRatio: databackend.PositionWithAssetRatio{Pos: databackend.Position{Sym: "MSFT", Shares: 4}}, MarketValue: 120},
				{PositionWithAssetRatio: databackend.PositionWithAssetRatio{Pos: databackend.Position{Sym: "AAPL", Shares: 2}}, MarketValue: 20},
			},
		},
	}
	var got map[string]watchlistResult
	if err := json.Unmarshal([]byte(output), &got); err != nil {
		t.Fatalf("unmarshal WATCH output: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("WATCH output = %#v, want %#v", got, want)
	}
	if !reflect.DeepEqual(backend.positionCalls, []string{"MSFT", "AAPL", "GOOG", "AAPL"}) {
		t.Errorf("position calls = %v, want backend watchlist/ticker order", backend.positionCalls)
	}
	if !backend.lastBrokerWasNil {
		t.Error("CalculatePositionAndVWAP() broker was not nil")
	}
	if backend.lastPortfolio != nil {
		t.Errorf("GetWatchList() portfolio = %v, want nil", *backend.lastPortfolio)
	}
}

func TestWatchCommandFiltersByPortfolio(t *testing.T) {
	backend := &watchTestBackend{
		shares: map[string]float64{"AAPL": 2, "NVDA": 3},
		watchlists: []databackend.Watchlist{
			{Name: "Other", Tickers: []string{"MSFT"}},
			{Name: "Core", Tickers: []string{"NVDA", "AAPL"}},
		},
	}
	output, err := executeWatchWithPriceForTest(t, backend, map[string]string{"portfolio": "Core"}, true, func(_ context.Context, tickers []string) (map[string]float64, error) {
		if !reflect.DeepEqual(tickers, []string{"AAPL", "NVDA"}) {
			t.Errorf("requested tickers = %v, want [AAPL NVDA]", tickers)
		}
		return map[string]float64{"AAPL": 25, "NVDA": 25}, nil
	})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if backend.lastPortfolio == nil || *backend.lastPortfolio != "Core" {
		t.Errorf("GetWatchList() portfolio = %v, want Core", backend.lastPortfolio)
	}
	if !reflect.DeepEqual(backend.positionCalls, []string{"NVDA", "AAPL"}) {
		t.Errorf("position calls = %v, want backend ticker order [NVDA AAPL]", backend.positionCalls)
	}
	if output == "" {
		t.Error("WATCH output is empty")
	}
	var got map[string]watchlistResult
	if err := json.Unmarshal([]byte(output), &got); err != nil {
		t.Fatalf("unmarshal WATCH output: %v", err)
	}
	want := map[string]watchlistResult{
		"Core": {
			MarketValue: 125,
			Positions: []watchPosition{
				{PositionWithAssetRatio: databackend.PositionWithAssetRatio{Pos: databackend.Position{Sym: "NVDA", Shares: 3}}, MarketValue: 75},
				{PositionWithAssetRatio: databackend.PositionWithAssetRatio{Pos: databackend.Position{Sym: "AAPL", Shares: 2}}, MarketValue: 50},
			},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("WATCH output = %#v, want grouped output %#v", got, want)
	}
}

func TestWatchCommandDoesNotPrintPartialJSONOnPositionError(t *testing.T) {
	positionErr := errors.New("position failed")
	backend := &watchTestBackend{
		watchlists:     []databackend.Watchlist{{Name: "Core", Tickers: []string{"AAPL", "GOOG"}}},
		positionErrSym: "GOOG",
		positionErr:    positionErr,
	}
	output, err := executeWatchWithPriceForTest(t, backend, map[string]string{}, true, func(context.Context, []string) (map[string]float64, error) {
		return map[string]float64{"AAPL": 10}, nil
	})
	if !errors.Is(err, positionErr) {
		t.Fatalf("Execute() error = %v, want wrapped position error", err)
	}
	if output != "" {
		t.Errorf("WATCH output = %q, want no partial output", output)
	}
}

func TestWatchCommandDoesNotPrintJSONOnLastPriceError(t *testing.T) {
	priceErr := errors.New("price unavailable")
	backend := &watchTestBackend{
		watchlists: []databackend.Watchlist{{Name: "Core", Tickers: []string{"AAPL"}}},
	}
	output, err := executeWatchWithPriceForTest(t, backend, map[string]string{}, true, func(context.Context, []string) (map[string]float64, error) {
		return nil, priceErr
	})
	if !errors.Is(err, priceErr) {
		t.Fatalf("Execute() error = %v, want wrapped price error", err)
	}
	if output != "" {
		t.Errorf("WATCH output = %q, want no output", output)
	}
}

func TestWatchCommandDoesNotPrintJSONWhenLastPriceIsMissing(t *testing.T) {
	backend := &watchTestBackend{
		watchlists: []databackend.Watchlist{{Name: "Core", Tickers: []string{"AAPL", "GOOG"}}},
	}
	output, err := executeWatchWithPriceForTest(t, backend, map[string]string{}, true, func(context.Context, []string) (map[string]float64, error) {
		return map[string]float64{"AAPL": 10}, nil
	})
	if err == nil || !strings.Contains(err.Error(), `"GOOG"`) {
		t.Fatalf("Execute() error = %v, want missing GOOG price error", err)
	}
	if output != "" {
		t.Errorf("WATCH output = %q, want no output", output)
	}
}

func TestWatchCommandRejectsUnusablePrice(t *testing.T) {
	backend := &watchTestBackend{
		watchlists: []databackend.Watchlist{{Name: "Core", Tickers: []string{"AAPL"}}},
	}
	output, err := executeWatchWithPriceForTest(t, backend, map[string]string{}, true, func(context.Context, []string) (map[string]float64, error) {
		return map[string]float64{"AAPL": 0}, nil
	})
	// The strict positionPrices path reports an unusable price; a key-existence
	// check over fetchPositionPrices would report "no price returned" instead.
	if err == nil || !strings.Contains(err.Error(), `no valid price returned for "AAPL"`) {
		t.Fatalf("Execute() error = %v, want strict positionPrices error", err)
	}
	if output != "" {
		t.Errorf("WATCH output = %q, want no output", output)
	}
}

func TestWatchCommandRejectsStreamedUnusableQuote(t *testing.T) {
	backend := &watchTestBackend{
		shares:     map[string]float64{"AAPL": 2},
		watchlists: []databackend.Watchlist{{Name: "Core", Tickers: []string{"AAPL"}}},
	}
	service := mktdata.NewMktData()
	service.RegisterMktDataFeed(c.QuoteSourceYahoo, &posZeroQuoteFeed{symbol: "AAPL"})
	if err := service.Start(mktdata.MktDataConfig{CachePath: filepath.Join(t.TempDir(), "cache.json"), Cfg: &c.Config{App: c.AppCfg{MktDataFeed: c.QuoteSourceYahoo}}}); err != nil {
		t.Fatal(err)
	}
	defer service.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output, err := (&WatchCmd{}).Execute(ctx, &setup.AppCtx{Db: backend, MktData: &posMarketData{MktData: service}}, map[string]string{}, true)
	if err == nil || !strings.Contains(err.Error(), "no usable price for [AAPL]") {
		t.Fatalf("Execute() error = %v, want unusable streamed quote error", err)
	}
	if output != "" {
		t.Errorf("WATCH output = %q, want no output", output)
	}
}

func TestWatchCommandSkipsBackendWhenJSONIsDisabled(t *testing.T) {
	backend := &watchTestBackend{}
	output, err := executeWatchForTest(t, backend, map[string]string{}, false)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if output != "" {
		t.Errorf("WATCH output = %q, want empty output", output)
	}
	if backend.watchlistCalls != 0 || len(backend.positionCalls) != 0 {
		t.Errorf("backend called with JSON disabled: watchlists=%d positions=%v", backend.watchlistCalls, backend.positionCalls)
	}
}

func TestParseWatchArgs(t *testing.T) {
	portfolio, err := parseWatchArgs(map[string]string{"portfolio": "Core"})
	if err != nil {
		t.Fatalf("parseWatchArgs() error = %v", err)
	}
	if portfolio == nil || *portfolio != "Core" {
		t.Errorf("portfolio = %v, want Core", portfolio)
	}
	if _, err := parseWatchArgs(map[string]string{"ticker": "AAPL"}); err == nil {
		t.Error("parseWatchArgs() accepted unexpected ticker argument")
	}
}

func executeWatchForTest(t *testing.T, backend databackend.DataBackend, args map[string]string, jsonOutput bool) (string, error) {
	return executeWatchWithPriceForTest(t, backend, args, jsonOutput, func(_ context.Context, tickers []string) (map[string]float64, error) {
		prices := make(map[string]float64, len(tickers))
		for _, ticker := range tickers {
			prices[ticker] = 1
		}
		return prices, nil
	})
}

func executeWatchWithPriceForTest(t *testing.T, backend databackend.DataBackend, args map[string]string, jsonOutput bool, getLastPrice GetLastPrice) (string, error) {
	t.Helper()
	return (&WatchCmd{}).Execute(context.Background(), &setup.AppCtx{Db: backend, GetLastPrice: getLastPrice}, args, jsonOutput)
}
