package alpaca

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alpacahq/alpaca-trade-api-go/v3/marketdata"
	c "github.com/murphytalk/urphin/internal"
)

func TestGetPricesUsesOneIEXSnapshotBatch(t *testing.T) {
	client := &fakeSnapshotClient{
		snapshots: map[string]*marketdata.Snapshot{
			"AAPL": {LatestTrade: &marketdata.Trade{Price: 100}},
			"MSFT": {LatestTrade: &marketdata.Trade{Price: 200}},
		},
	}

	got, err := getPrices(context.Background(), client, []string{"MSFT", "AAPL", "AAPL"})
	if err != nil {
		t.Fatalf("getPrices() error = %v", err)
	}
	if calls := client.callsSnapshot(); !reflect.DeepEqual(calls, [][]string{{"AAPL", "MSFT"}}) {
		t.Errorf("requested symbols = %v, want [[AAPL MSFT]]", calls)
	}
	client.mu.Lock()
	request := client.request
	client.mu.Unlock()
	if request.Feed != marketdata.IEX {
		t.Errorf("snapshot feed = %q, want %q", request.Feed, marketdata.IEX)
	}
	want := map[string]float64{"AAPL": 100, "MSFT": 200}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("getPrices() = %v, want %v", got, want)
	}
}

func TestAssetQuoteFromSnapshotUsesTradeAndSnapshotFields(t *testing.T) {
	timestamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	quote, gotTimestamp, err := assetQuoteFromSnapshot("AAPL", &marketdata.Snapshot{
		LatestTrade:  &marketdata.Trade{Price: 110, Timestamp: timestamp},
		LatestQuote:  &marketdata.Quote{BidPrice: 100, AskPrice: 102},
		DailyBar:     &marketdata.Bar{Open: 105, High: 112, Low: 104, Volume: 1234},
		PrevDailyBar: &marketdata.Bar{Close: 100},
	})
	if err != nil {
		t.Fatalf("assetQuoteFromSnapshot() error = %v", err)
	}
	if gotTimestamp != timestamp {
		t.Errorf("timestamp = %v, want %v", gotTimestamp, timestamp)
	}
	if quote.QuotePrice.Price != 110 || quote.QuotePrice.Change != 10 || quote.QuotePrice.ChangePercent != 10 {
		t.Errorf("quote price/change = %+v, want 110/10/10", quote.QuotePrice)
	}
	if quote.QuotePrice.PriceOpen != 105 || quote.QuotePrice.PriceDayHigh != 112 ||
		quote.QuotePrice.PriceDayLow != 104 || quote.QuotePrice.PricePrevClose != 100 {
		t.Errorf("quote daily fields = %+v", quote.QuotePrice)
	}
	if quote.QuoteExtended.Volume != 1234 || quote.QuoteSource != c.QuoteSourceAlpaca ||
		quote.Currency.FromCurrencyCode != "USD" || quote.Meta.SymbolInSourceAPI != "AAPL" {
		t.Errorf("asset quote mapping = %+v", quote)
	}
}

func TestAssetQuoteFromSnapshotFallsBackToValidQuoteMidpoint(t *testing.T) {
	timestamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	quote, gotTimestamp, err := assetQuoteFromSnapshot("AAPL", &marketdata.Snapshot{
		LatestQuote: &marketdata.Quote{BidPrice: 100, AskPrice: 102, Timestamp: timestamp},
	})
	if err != nil {
		t.Fatalf("assetQuoteFromSnapshot() error = %v", err)
	}
	if quote.QuotePrice.Price != 101 || gotTimestamp != timestamp {
		t.Errorf("fallback price/timestamp = %v/%v, want 101/%v", quote.QuotePrice.Price, gotTimestamp, timestamp)
	}
}

func TestGetPricesReportsMissingTickersWithPartialPrices(t *testing.T) {
	client := &fakeSnapshotClient{
		snapshots: map[string]*marketdata.Snapshot{
			"AAPL": {LatestTrade: &marketdata.Trade{Price: 100}},
			"GOOG": {LatestQuote: &marketdata.Quote{BidPrice: 0, AskPrice: 0}},
		},
	}

	got, err := getPrices(context.Background(), client, []string{"AAPL", "GOOG"})
	if err == nil || !strings.Contains(err.Error(), `"GOOG"`) {
		t.Fatalf("getPrices() error = %v, want unusable GOOG snapshot error", err)
	}
	if len(got) != 1 || got["AAPL"] != 100 {
		t.Errorf("getPrices() = %v, want partial AAPL price", got)
	}
}

func TestExportedGetPricesReturnsPartialPricesAndPropagatesContext(t *testing.T) {
	original := newSnapshotClient
	t.Cleanup(func() { newSnapshotClient = original })

	client := &fakeSnapshotClient{
		snapshots: map[string]*marketdata.Snapshot{
			"AAPL": {LatestTrade: &marketdata.Trade{Price: 100}},
			"GOOG": {LatestQuote: &marketdata.Quote{BidPrice: 0, AskPrice: 0}},
		},
	}
	newSnapshotClient = func(c.KeySecretCfg) snapshotClient { return client }

	creds := c.KeySecretCfg{Key: "test-key", Secret: "test-secret"}
	got, err := GetPrices(context.Background(), []string{"AAPL", "GOOG"}, creds)
	if err == nil || !strings.Contains(err.Error(), `"GOOG"`) {
		t.Fatalf("GetPrices() error = %v, want missing GOOG error", err)
	}
	if len(got) != 1 || got["AAPL"] != 100 {
		t.Errorf("GetPrices() = %v, want partial AAPL price", got)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	newSnapshotClient = func(c.KeySecretCfg) snapshotClient {
		return &fakeSnapshotClient{entered: entered, release: release}
	}
	prices, err := GetPrices(canceledCtx, []string{"AAPL"}, creds)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("GetPrices(canceled) error = %v, want context.Canceled", err)
	}
	if prices != nil {
		t.Errorf("GetPrices(canceled) prices = %v, want nil", prices)
	}
}

// TestGetQuoteEntriesIsolatesMissingTickers pins the P2 split: a missing
// snapshot only drops that ticker while the rest of the batch succeeds.
func TestGetQuoteEntriesIsolatesMissingTickers(t *testing.T) {
	client := &fakeSnapshotClient{
		snapshots: map[string]*marketdata.Snapshot{
			"AAPL": {LatestTrade: &marketdata.Trade{Price: 100}},
		},
	}

	entries, missing, err := getQuoteEntries(context.Background(), client, []string{"AAPL", "GARBAGE"})
	if err != nil {
		t.Fatalf("getQuoteEntries() error = %v, want partial success", err)
	}
	if len(entries) != 1 || entries["AAPL"].quote.QuotePrice.Price != 100 {
		t.Errorf("entries = %v, want AAPL only", entries)
	}
	if !reflect.DeepEqual(missing, []string{"GARBAGE"}) {
		t.Errorf("missing = %v, want [GARBAGE]", missing)
	}
}

func TestGetPricesPropagatesSnapshotFailure(t *testing.T) {
	snapshotErr := errors.New("request failed")
	got, err := getPrices(context.Background(), &fakeSnapshotClient{err: snapshotErr}, []string{"AAPL"})
	if !errors.Is(err, snapshotErr) {
		t.Fatalf("getPrices() error = %v, want wrapped snapshot error", err)
	}
	if got != nil {
		t.Errorf("getPrices() = %v, want nil prices on error", got)
	}
}

func TestValidQuoteRejectsInvalidMarkets(t *testing.T) {
	for _, test := range []struct {
		bid float64
		ask float64
	}{
		{bid: 0, ask: 1},
		{bid: 2, ask: 1},
		{bid: math.NaN(), ask: 1},
		{bid: 1, ask: math.Inf(1)},
	} {
		if validQuote(test.bid, test.ask) {
			t.Errorf("validQuote(%v, %v) = true, want false", test.bid, test.ask)
		}
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (roundTripper roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTripper(request)
}

func TestSnapshotTransportCancelsWhenOperationContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	entered := make(chan struct{})
	transport := contextRoundTripper{
		ctx: ctx,
		base: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
			close(entered)
			<-request.Context().Done()
			return nil, request.Context().Err()
		}),
	}
	result := make(chan error, 1)
	go func() {
		_, err := transport.RoundTrip(httptest.NewRequest(http.MethodGet, "https://example.test", nil))
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("snapshot request did not enter transport")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("RoundTrip() error = %v, want context canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("snapshot transport did not cancel")
	}
}

// TestGetPricesPropagatesContextCancellation pins the E5 ctx threading: a
// canceled request context must abort the snapshot call instead of running on
// context.Background.
func TestGetPricesPropagatesContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	client := &fakeSnapshotClient{entered: entered, release: release}
	result := make(chan error, 1)
	go func() {
		_, err := getPrices(ctx, client, []string{"AAPL"})
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("snapshot call did not start")
	}
	cancel()
	close(release)
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("getPrices() error = %v, want context canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("getPrices did not observe the canceled context")
	}
}

func TestIsRegularSessionUsesCachedNewYorkLocation(t *testing.T) {
	session := time.Date(2026, time.November, 3, 14, 30, 0, 0, time.UTC) // Tuesday 09:30 ET
	bar := &marketdata.Bar{Timestamp: session, Close: 100}
	if !isRegularSession(session, bar) {
		t.Fatal("isRegularSession(Tuesday 09:30 ET) = false, want true")
	}
	afterClose := time.Date(2026, time.November, 3, 21, 0, 0, 0, time.UTC) // 16:00 ET
	if isRegularSession(afterClose, bar) {
		t.Error("isRegularSession(16:00 ET) = true, want false")
	}
	weekend := time.Date(2026, time.November, 7, 15, 0, 0, 0, time.UTC)
	if isRegularSession(weekend, bar) {
		t.Error("isRegularSession(Saturday) = true, want false")
	}

	original := newYorkLocation
	newYorkLocation = nil
	t.Cleanup(func() { newYorkLocation = original })
	if isRegularSession(session, bar) {
		t.Error("isRegularSession with unavailable tzdata = true, want fail-safe false")
	}
}
