package alpaca

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alpacahq/alpaca-trade-api-go/v3/marketdata"
	"github.com/alpacahq/alpaca-trade-api-go/v3/marketdata/stream"
	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/marketdata/mktfeed"
	"github.com/murphytalk/urphin/internal/marketdata/mktfeed/actor"
)

type fakeSnapshotClient struct {
	mu        sync.Mutex
	snapshots map[string]*marketdata.Snapshot
	err       error
	calls     [][]string
	request   marketdata.GetSnapshotRequest
	entered   chan struct{}
	release   chan struct{}
}

func (f *fakeSnapshotClient) GetSnapshots(ctx context.Context, symbols []string, request marketdata.GetSnapshotRequest) (map[string]*marketdata.Snapshot, error) {
	f.mu.Lock()
	f.calls = append(f.calls, append([]string(nil), symbols...))
	f.request = request
	snapshots, err, entered, release := f.snapshots, f.err, f.entered, f.release
	f.mu.Unlock()
	if entered != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return snapshots, err
}

func (f *fakeSnapshotClient) setResult(snapshots map[string]*marketdata.Snapshot, err error) {
	f.mu.Lock()
	f.snapshots, f.err = snapshots, err
	f.mu.Unlock()
}

func (f *fakeSnapshotClient) callsSnapshot() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := make([][]string, len(f.calls))
	for i := range f.calls {
		result[i] = append([]string(nil), f.calls[i]...)
	}
	return result
}

type fakeStreamClient struct {
	mu sync.Mutex

	initial         []string
	current         map[string]struct{}
	subscribed      [][]string
	unsubscribed    [][]string
	subscribeErr    error
	subscribeErrors []error
	symbolLimit     int
	unsubErrors     []error
	terminated      chan error
	callbacks       streamCallbacks
	connectStart    chan struct{}
	connectBlock    bool
	subscribeStart  chan struct{}
	subscribeBlock  <-chan struct{}
}

func newFakeStreamClient(initial []string, callbacks streamCallbacks) *fakeStreamClient {
	return &fakeStreamClient{
		initial:    append([]string(nil), initial...),
		current:    symbolSet(initial),
		terminated: make(chan error, 1),
		callbacks:  callbacks,
	}
}

func (f *fakeStreamClient) Connect(ctx context.Context) error {
	if f.connectStart != nil {
		select {
		case f.connectStart <- struct{}{}:
		default:
		}
	}
	if f.connectBlock {
		<-ctx.Done()
		return ctx.Err()
	}
	f.callbacks.connected()
	return nil
}

func (f *fakeStreamClient) SubscribeToQuotes(_ func(stream.Quote), symbols ...string) error {
	if f.subscribeStart != nil {
		select {
		case f.subscribeStart <- struct{}{}:
		default:
		}
	}
	if f.subscribeBlock != nil {
		<-f.subscribeBlock
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subscribed = append(f.subscribed, append([]string(nil), symbols...))
	if len(f.subscribeErrors) > 0 {
		err := f.subscribeErrors[0]
		f.subscribeErrors = f.subscribeErrors[1:]
		if err != nil {
			return err
		}
	}
	if f.symbolLimit > 0 {
		next := symbolSet(keys(f.current))
		for _, symbol := range symbols {
			next[symbol] = struct{}{}
		}
		if len(next) > f.symbolLimit {
			return stream.ErrSymbolLimitExceeded
		}
	}
	if f.subscribeErr != nil {
		return f.subscribeErr
	}
	for _, symbol := range symbols {
		f.current[symbol] = struct{}{}
	}
	return nil
}

func (f *fakeStreamClient) UnsubscribeFromQuotes(symbols ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unsubscribed = append(f.unsubscribed, append([]string(nil), symbols...))
	var err error
	if len(f.unsubErrors) > 0 {
		err, f.unsubErrors = f.unsubErrors[0], f.unsubErrors[1:]
	}
	if err != nil {
		return err
	}
	for _, symbol := range symbols {
		delete(f.current, symbol)
	}
	return nil
}

func (f *fakeStreamClient) Terminated() <-chan error { return f.terminated }

func (f *fakeStreamClient) currentSymbols() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return keys(f.current)
}

func (f *fakeStreamClient) reconnect() {
	// The Alpaca SDK reapplies its acknowledged current subscription set.
	f.callbacks.connected()
}

func newFeedForTest(t *testing.T, snapshots *fakeSnapshotClient, factory streamClientFactory, updates chan c.QuoteUpdate, feedErrors chan error) *MktDataFeed {
	t.Helper()
	feed, err := NewMktDataFeed(Config{
		Ctx:                  context.Background(),
		Credentials:          c.KeySecretCfg{Key: "test", Secret: "test"},
		ChanError:            feedErrors,
		ChanUpdateAssetQuote: updates,
		snapshotClient:       snapshots,
		streamClientFactory:  factory,
	})
	if err != nil {
		t.Fatalf("NewMktDataFeed() error = %v", err)
	}
	t.Cleanup(func() { _ = feed.Stop() })
	return feed
}

func streamFactoryFor(t *testing.T, configure func(*fakeStreamClient)) (streamClientFactory, func() *fakeStreamClient) {
	t.Helper()
	var mu sync.Mutex
	var client *fakeStreamClient
	factory := func(initial []string, callbacks streamCallbacks) streamClient {
		created := newFakeStreamClient(initial, callbacks)
		if configure != nil {
			configure(created)
		}
		mu.Lock()
		client = created
		mu.Unlock()
		return created
	}
	get := func() *fakeStreamClient {
		mu.Lock()
		defer mu.Unlock()
		return client
	}
	return factory, get
}

func snapshotsAt(prices map[string]float64, timestamp time.Time) map[string]*marketdata.Snapshot {
	snapshots := make(map[string]*marketdata.Snapshot, len(prices))
	for symbol, price := range prices {
		snapshots[symbol] = &marketdata.Snapshot{LatestTrade: &marketdata.Trade{Price: price, Timestamp: timestamp}}
	}
	return snapshots
}

func TestSetSymbolsSnapshotsAndUpdatesLiveSubscriptions(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 10, "MSFT": 20, "NVDA": 50}, stamp)}
	factory, getStream := streamFactoryFor(t, nil)
	feed := newFeedForTest(t, snapshotClient, factory, nil, nil)
	if err := feed.SetSymbols(context.Background(), []string{"MSFT", "AAPL", "AAPL"}, 11); err != nil {
		t.Fatalf("SetSymbols(initial) error = %v", err)
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	client := getStream()
	if client == nil || len(client.initial) != 0 || !reflect.DeepEqual(client.currentSymbols(), []string{"AAPL", "MSFT"}) {
		t.Fatalf("initial connection symbols = %v, want empty; acknowledged subscriptions should contain AAPL and MSFT", client.initial)
	}

	if err := feed.SetSymbols(context.Background(), []string{"NVDA", "AAPL"}, 12); err != nil {
		t.Fatalf("SetSymbols(update) error = %v", err)
	}
	if !reflect.DeepEqual(snapshotClient.callsSnapshot(), [][]string{{"AAPL", "MSFT"}, {"AAPL", "MSFT"}, {"NVDA"}}) {
		t.Errorf("snapshot calls = %v", snapshotClient.callsSnapshot())
	}
	if !reflect.DeepEqual(client.subscribed, [][]string{{"AAPL", "MSFT"}, {"NVDA"}}) || !reflect.DeepEqual(client.unsubscribed, [][]string{{"MSFT"}}) {
		t.Errorf("subscription changes = subscribe %v, unsubscribe %v", client.subscribed, client.unsubscribed)
	}
	if !reflect.DeepEqual(client.currentSymbols(), []string{"AAPL", "NVDA"}) {
		t.Errorf("acknowledged subscriptions = %v, want [AAPL NVDA]", client.currentSymbols())
	}
	quotes, err := feed.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatalf("GetAssetQuotes() error = %v", err)
	}
	if len(quotes) != 2 || quotes[0].Symbol != "AAPL" || quotes[1].Symbol != "NVDA" || quotes[1].QuotePrice.Price != 50 || quotes[1].Generation != 12 {
		t.Errorf("quotes after update = %+v", quotes)
	}
}

func TestSetSymbolsSnapshotFailurePreservesDesiredSetAndCache(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 10}, stamp)}
	factory, _ := streamFactoryFor(t, nil)
	feed := newFeedForTest(t, snapshotClient, factory, nil, nil)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL"}, 3); err != nil {
		t.Fatalf("SetSymbols(initial) error = %v", err)
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	snapshotClient.setResult(nil, errors.New("snapshot unavailable"))
	if err := feed.SetSymbols(context.Background(), []string{"AAPL", "GOOG"}, 4); err == nil || !strings.Contains(err.Error(), "snapshot unavailable") {
		t.Fatalf("SetSymbols() error = %v, want snapshot failure", err)
	}
	quotes, err := feed.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatalf("GetAssetQuotes() error = %v", err)
	}
	if len(quotes) != 1 || quotes[0].Symbol != "AAPL" || quotes[0].QuotePrice.Price != 10 || quotes[0].Generation != 3 {
		t.Errorf("cache after snapshot failure = %+v", quotes)
	}
}

func TestStreamQuotesUpdateOwnedCacheAndIgnoreInvalidOrOldQuotes(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	updates := make(chan c.QuoteUpdate, 2)
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 100}, stamp)}
	snapshotClient.snapshots["AAPL"].PrevDailyBar = &marketdata.Bar{Close: 100}
	factory, getStream := streamFactoryFor(t, nil)
	feed := newFeedForTest(t, snapshotClient, factory, updates, nil)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL"}, 17); err != nil {
		t.Fatalf("SetSymbols() error = %v", err)
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	getStream().callbacks.quote(stream.Quote{Symbol: "AAPL", BidPrice: 110, AskPrice: 112, Timestamp: stamp.Add(time.Second)})
	update := receiveUpdate(t, updates)
	if update.Symbol != "AAPL" || update.Generation != 17 || update.Revision != stamp.Add(time.Second).UnixNano() ||
		update.QuotePrice.Price != 111 || update.QuotePrice.Change != 11 || update.QuotePrice.ChangePercent != 11 {
		t.Errorf("stream update = %+v", update)
	}
	quotes, err := feed.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatalf("GetAssetQuotes() error = %v", err)
	}
	if update.QuotePrice == quotes[0].QuotePrice {
		t.Fatal("published and cached prices share a pointer")
	}
	update.QuotePrice.Price = 999
	if quotes[0].QuotePrice.Price != 111 {
		t.Errorf("mutating published payload changed cache: %v", quotes[0].QuotePrice.Price)
	}

	getStream().callbacks.quote(stream.Quote{Symbol: "AAPL", BidPrice: 120, AskPrice: 119, Timestamp: stamp.Add(2 * time.Second)})
	getStream().callbacks.quote(stream.Quote{Symbol: "AAPL", BidPrice: 90, AskPrice: 92, Timestamp: stamp})
	if got := receiveQuotes(t, feed)[0].QuotePrice.Price; got != 111 {
		t.Errorf("price after invalid/stale quote = %v, want 111", got)
	}
	if len(updates) != 0 {
		t.Errorf("extra stream updates = %d, want none", len(updates))
	}
}

func TestFailedUnsubscribePreservesSubscription(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 10, "MSFT": 20, "NVDA": 30}, stamp)}
	factory, getStream := streamFactoryFor(t, nil)
	feed := newFeedForTest(t, snapshotClient, factory, nil, nil)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL", "MSFT"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	client := getStream()
	client.mu.Lock()
	client.unsubErrors = []error{errors.New("unsubscribe failed"), nil}
	client.mu.Unlock()
	err := feed.SetSymbols(context.Background(), []string{"AAPL", "NVDA"}, 2)
	if err == nil || !strings.Contains(err.Error(), "unsubscribe failed") {
		t.Fatalf("SetSymbols() error = %v, want unsubscribe failure", err)
	}
	if !reflect.DeepEqual(client.currentSymbols(), []string{"AAPL", "MSFT"}) {
		t.Errorf("subscriptions after failed unsubscribe = %v, want [AAPL MSFT]", client.currentSymbols())
	}
	if len(client.subscribed) != 1 || !reflect.DeepEqual(client.unsubscribed, [][]string{{"MSFT"}}) {
		t.Errorf("failed unsubscribe calls = subscribe %v, unsubscribe %v", client.subscribed, client.unsubscribed)
	}
}

func TestFailedSubscribeKeepsAppliedSetForNextReconciliation(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 10, "MSFT": 20, "NVDA": 30}, stamp)}
	factory, getStream := streamFactoryFor(t, nil)
	feed := newFeedForTest(t, snapshotClient, factory, nil, nil)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL", "MSFT"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	client := getStream()
	client.mu.Lock()
	client.subscribeErrors = []error{errors.New("subscribe failed")}
	client.mu.Unlock()
	err := feed.SetSymbols(context.Background(), []string{"AAPL", "NVDA"}, 2)
	if err == nil || !strings.Contains(err.Error(), "subscribe failed") {
		t.Fatalf("SetSymbols() error = %v, want subscribe error", err)
	}
	if !reflect.DeepEqual(client.currentSymbols(), []string{"AAPL"}) {
		t.Fatalf("applied subscriptions after failed subscribe = %v", client.currentSymbols())
	}
	if err := feed.SetSymbols(context.Background(), []string{"AAPL"}, 3); err != nil {
		t.Fatalf("SetSymbols(reconcile) error = %v", err)
	}
	if !reflect.DeepEqual(client.currentSymbols(), []string{"AAPL"}) {
		t.Errorf("applied subscriptions after reconciliation = %v, want [AAPL]", client.currentSymbols())
	}
}

func TestReconnectUsesSDKCurrentAcknowledgedSubscriptions(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 10, "MSFT": 20, "NVDA": 30}, stamp)}
	factory, getStream := streamFactoryFor(t, nil)
	feed := newFeedForTest(t, snapshotClient, factory, nil, nil)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL", "MSFT"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	client := getStream()
	if err := feed.SetSymbols(context.Background(), []string{"AAPL", "NVDA"}, 2); err != nil {
		t.Fatal(err)
	}
	client.reconnect()
	waitForCondition(t, func() bool { return len(client.subscribed) == 2 })
	if !reflect.DeepEqual(client.currentSymbols(), []string{"AAPL", "NVDA"}) {
		t.Errorf("SDK restored subscriptions = %v", client.currentSymbols())
	}
	if !reflect.DeepEqual(client.subscribed, [][]string{{"AAPL", "MSFT"}, {"NVDA"}}) {
		t.Errorf("application replayed subscriptions after reconnect: %v", client.subscribed)
	}
}

func TestOwnerRemainsResponsiveWhileSubscriptionAckWaitsAndStopJoins(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 10, "NVDA": 20}, stamp)}
	entered, release := make(chan struct{}, 1), make(chan struct{})
	factory, getStream := streamFactoryFor(t, nil)
	feed := newFeedForTest(t, snapshotClient, factory, nil, nil)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL"}, 1); err != nil {
		t.Fatal(err)
	}
	// Block the later update after initial subscriptions have been acknowledged.
	if err := feed.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	client := getStream()
	client.subscribeStart = entered
	client.subscribeBlock = release
	setDone := make(chan error, 1)
	go func() { setDone <- feed.SetSymbols(context.Background(), []string{"AAPL", "NVDA"}, 2) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("subscribe did not start")
	}
	quotesDone := make(chan error, 1)
	go func() {
		quotes, err := feed.Snapshot(context.Background(), false)
		if err == nil && (len(quotes) != 1 || quotes[0].Symbol != "AAPL") {
			err = errors.New("unexpected cached quotes while subscription was pending")
		}
		quotesDone <- err
	}()
	select {
	case err := <-quotesDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("owner blocked while SDK awaited subscription acknowledgement")
	}
	stopDone := make(chan error, 1)
	go func() { stopDone <- feed.Stop() }()
	select {
	case err := <-stopDone:
		t.Fatalf("Stop returned before subscription worker joined: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	if err := <-stopDone; err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if err := feed.Stop(); err != nil {
		t.Errorf("repeated Stop() error = %v", err)
	}
	if err := <-setDone; !errors.Is(err, errFeedStopped) {
		t.Errorf("SetSymbols() after stop = %v, want stopped error", err)
	}
	select {
	case <-feed.done:
	default:
		t.Fatal("Done remained open after Stop returned")
	}
}

func TestQuoteOutputBackpressureDoesNotBlockOwner(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 100}, stamp)}
	factory, getStream := streamFactoryFor(t, nil)
	updates := make(chan c.QuoteUpdate)
	feed := newFeedForTest(t, snapshotClient, factory, updates, nil)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL"}, 5); err != nil {
		t.Fatal(err)
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	getStream().callbacks.quote(stream.Quote{Symbol: "AAPL", BidPrice: 100, AskPrice: 102, Timestamp: stamp.Add(time.Second)})
	waitForCondition(t, func() bool {
		quotes, err := feed.Snapshot(context.Background(), false)
		return err == nil && len(quotes) == 1 && quotes[0].QuotePrice.Price == 101
	})
	// The owner never blocks on the output; the parked burst update is
	// delivered by the outbound pump once a reader appears instead of being
	// silently dropped.
	select {
	case <-updates:
	case <-time.After(2 * time.Second):
		t.Error("parked update was dropped instead of delivered")
	}
}

func TestStopCancelsSnapshotAndConnectWorkers(t *testing.T) {
	t.Run("snapshot", func(t *testing.T) {
		entered, release := make(chan struct{}, 1), make(chan struct{})
		snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 10}, time.Now()), entered: entered, release: release}
		factory, _ := streamFactoryFor(t, nil)
		feed := newFeedForTest(t, snapshotClient, factory, nil, nil)
		set := actor.NewCommand(context.Background(), 41, actor.SetSymbols, []string{"AAPL"}, 1)
		feed.commands <- set
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("snapshot did not start")
		}
		if err := feed.Stop(); err != nil {
			t.Fatalf("Stop() error = %v", err)
		}
		if err := feed.Stop(); err != nil {
			t.Fatalf("repeated Stop() error = %v", err)
		}
		select {
		case result := <-set.Reply():
			if !errors.Is(result.Err, errFeedStopped) {
				t.Errorf("SetSymbols actor result after stop = %+v", result)
			}
		case <-time.After(time.Second):
			t.Fatal("SetSymbols actor command did not complete")
		}
	})

	t.Run("connect", func(t *testing.T) {
		entered := make(chan struct{}, 1)
		snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 10}, time.Now())}
		factory, _ := streamFactoryFor(t, func(client *fakeStreamClient) {
			client.connectStart = entered
			client.connectBlock = true
		})
		feed := newFeedForTest(t, snapshotClient, factory, nil, nil)
		if err := feed.SetSymbols(context.Background(), []string{"AAPL"}, 1); err != nil {
			t.Fatal(err)
		}
		startDone := make(chan error, 1)
		go func() { startDone <- feed.Start(context.Background()) }()
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("connect did not start")
		}
		if err := feed.Stop(); err != nil {
			t.Fatalf("Stop() error = %v", err)
		}
		if err := <-startDone; !errors.Is(err, errFeedStopped) {
			t.Errorf("Start() after stop = %v", err)
		}
	})
}

func TestFreshSnapshotCannotOverwriteNewerLiveQuote(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 100}, stamp)}
	factory, getStream := streamFactoryFor(t, nil)
	feed := newFeedForTest(t, snapshotClient, factory, nil, nil)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snapshotClient.mu.Lock()
	snapshotClient.snapshots = snapshotsAt(map[string]float64{"AAPL": 99}, stamp.Add(time.Second))
	snapshotClient.entered, snapshotClient.release = entered, release
	snapshotClient.mu.Unlock()
	freshDone := make(chan []c.QuoteUpdate, 1)
	freshErr := make(chan error, 1)
	go func() {
		quotes, err := feed.Snapshot(context.Background(), true)
		if err != nil {
			freshErr <- err
			return
		}
		freshDone <- quotes
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("fresh snapshot did not start")
	}
	getStream().callbacks.quote(stream.Quote{Symbol: "AAPL", BidPrice: 100, AskPrice: 102, Timestamp: stamp.Add(2 * time.Second)})
	waitForCondition(t, func() bool {
		quotes, err := feed.Snapshot(context.Background(), false)
		return err == nil && len(quotes) == 1 && quotes[0].QuotePrice.Price == 101
	})
	close(release)
	select {
	case err := <-freshErr:
		t.Fatalf("GetAssetQuotes(true) error = %v", err)
	case quotes := <-freshDone:
		if len(quotes) != 1 || quotes[0].QuotePrice.Price != 101 {
			t.Errorf("fresh snapshot result rolled live quote backward: %+v", quotes)
		}
	case <-time.After(time.Second):
		t.Fatal("fresh snapshot did not finish")
	}
}

func TestTerminalStreamErrorStopsFeedAndRejectsCommands(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	feedErrors := make(chan error, 1)
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 10}, stamp)}
	factory, getStream := streamFactoryFor(t, nil)
	feed := newFeedForTest(t, snapshotClient, factory, nil, feedErrors)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	streamErr := errors.New("reconnect limit reached")
	getStream().terminated <- streamErr
	select {
	case <-feed.done:
	case <-time.After(time.Second):
		t.Fatal("feed did not stop after terminal stream error")
	}
	if result := feed.terminal; !errors.Is(result.Err, streamErr) {
		t.Errorf("TerminalResult() = %+v, want terminal stream error", result)
	}
	if err := feed.SetSymbols(context.Background(), []string{"MSFT"}, 2); err == nil || !errors.Is(err, streamErr) {
		t.Errorf("SetSymbols() after terminal error = %v", err)
	}
	select {
	case err := <-feedErrors:
		if !errors.Is(err, streamErr) {
			t.Errorf("reported stream error = %v", err)
		}
	default:
		t.Error("terminal stream error was not reported")
	}
}

func TestFeedCommandActorReturnsOwnedSnapshot(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 10}, stamp)}
	factory, _ := streamFactoryFor(t, nil)
	feed := newFeedForTest(t, snapshotClient, factory, nil, nil)
	set := actor.NewCommand(context.Background(), 81, actor.SetSymbols, []string{"AAPL"}, 7)
	feed.commands <- set
	if result := <-set.Reply(); result.Err != nil || result.OperationID != 81 || result.Generation != 7 {
		t.Fatalf("SetSymbols actor result = %+v", result)
	}
	get := actor.NewCommand(context.Background(), 82, actor.GetSnapshot, nil, 0)
	feed.commands <- get
	result := <-get.Reply()
	if result.Err != nil || result.Generation != 7 || len(result.Quotes) != 1 || result.Quotes[0].QuotePrice.Price != 10 {
		t.Fatalf("GetSnapshot actor result = %+v", result)
	}
}

func receiveUpdate(t *testing.T, updates <-chan c.QuoteUpdate) c.QuoteUpdate {
	t.Helper()
	select {
	case update := <-updates:
		return update
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for quote update")
		return c.QuoteUpdate{}
	}
}

func receiveQuotes(t *testing.T, feed *MktDataFeed) []c.QuoteUpdate {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		quotes, err := feed.Snapshot(context.Background(), false)
		if err == nil && len(quotes) > 0 {
			return quotes
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for quote cache update")
	return nil
}

// A market-open burst across more symbols than the Service quote channel
// buffers must not drop unseen symbols: same-symbol ticks coalesce and every
// distinct symbol reaches the output (E2).
func TestBurstDeliveryKeepsEverySymbol(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	snapshots := map[string]float64{"AAPL": 100, "MSFT": 200, "NVDA": 300, "SPY": 400}
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(snapshots, stamp)}
	for symbol := range snapshots {
		snapshotClient.snapshots[symbol].PrevDailyBar = &marketdata.Bar{Close: snapshots[symbol]}
	}
	factory, getStream := streamFactoryFor(t, nil)
	updates := make(chan c.QuoteUpdate, 2) // smaller than the 4-symbol burst
	feed := newFeedForTest(t, snapshotClient, factory, updates, nil)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL", "MSFT", "NVDA", "SPY"}, 5); err != nil {
		t.Fatal(err)
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	// 12 rapid ticks across 4 symbols: each symbol ticks 3 times, latest
	// midpoint = base + 3/2.
	for i := 1; i <= 3; i++ {
		for symbol, base := range snapshots {
			getStream().callbacks.quote(stream.Quote{Symbol: symbol, BidPrice: base, AskPrice: base + float64(i), Timestamp: stamp.Add(time.Duration(i) * time.Second)})
		}
	}
	latest := make(map[string]float64, len(snapshots))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		settled := true
		for symbol, base := range snapshots {
			if latest[symbol] != base+1.5 {
				settled = false
				break
			}
		}
		if settled {
			break
		}
		select {
		case update := <-updates:
			latest[update.Symbol] = update.QuotePrice.Price
		case <-time.After(100 * time.Millisecond):
		}
	}
	for symbol, base := range snapshots {
		if latest[symbol] != base+1.5 {
			t.Errorf("symbol %s latest delivered price = %v, want %v (burst dropped or coalesced wrong tick)", symbol, latest[symbol], base+1.5)
		}
	}
}

func waitForCondition(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition did not become true")
}

func TestSetSymbolsReplacesSubscriptionsAtSymbolLimit(t *testing.T) {
	stamp := time.Now()
	snapshots := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 10, "MSFT": 20, "NVDA": 30}, stamp)}
	factory, getStream := streamFactoryFor(t, func(client *fakeStreamClient) { client.symbolLimit = 2 })
	feed := newFeedForTest(t, snapshots, factory, nil, nil)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL", "MSFT"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := feed.SetSymbols(context.Background(), []string{"AAPL", "NVDA"}, 2); err != nil {
		t.Fatal(err)
	}
	if got := getStream().currentSymbols(); !reflect.DeepEqual(got, []string{"AAPL", "NVDA"}) {
		t.Fatalf("subscriptions = %v", got)
	}
}

func TestLimitedSubscribeKeepsUnlimitedLogicalSymbols(t *testing.T) {
	snapshots := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 10, "MSFT": 20, "NVDA": 30}, time.Now())}
	factory, getStream := streamFactoryFor(t, func(client *fakeStreamClient) { client.symbolLimit = 1 })
	feed := newFeedForTest(t, snapshots, factory, nil, nil)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL", "MSFT"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := feed.SetSymbols(context.Background(), []string{"AAPL", "NVDA"}, 2); err != nil {
		t.Fatal(err)
	}
	if got := getStream().currentSymbols(); !reflect.DeepEqual(got, []string{"AAPL"}) {
		t.Fatalf("subscriptions = %v", got)
	}
	quotes := receiveQuotes(t, feed)
	if len(quotes) != 2 || quotes[1].Symbol != "NVDA" || quotes[1].Generation != 2 {
		t.Fatalf("logical snapshot = %+v", quotes)
	}
}

func TestLimitedStreamPrioritizesVisibleSymbolsAndKeepsLogicalGeneration(t *testing.T) {
	ctx := context.Background()
	snapshots := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"A": 10, "B": 20, "C": 30, "D": 40}, time.Now())}
	factory, getStream := streamFactoryFor(t, func(client *fakeStreamClient) { client.symbolLimit = 2 })
	feed := newFeedForTest(t, snapshots, factory, nil, nil)
	if err := feed.SetVisibleSymbols(ctx, []string{"D"}); err != nil {
		t.Fatal(err)
	}
	if err := feed.SetSymbols(ctx, []string{"A", "B", "C", "D"}, 7); err != nil {
		t.Fatal(err)
	}
	if err := feed.Start(ctx); err != nil {
		t.Fatal(err)
	}
	client := getStream()
	if got := client.currentSymbols(); !reflect.DeepEqual(got, []string{"A", "D"}) {
		t.Fatalf("initial applied = %v", got)
	}
	if err := feed.SetVisibleSymbols(ctx, []string{"C", "D"}); err != nil {
		t.Fatal(err)
	}
	if got := client.currentSymbols(); !reflect.DeepEqual(got, []string{"C", "D"}) {
		t.Fatalf("switched applied = %v", got)
	}
	if err := feed.SetVisibleSymbols(ctx, []string{"A", "B", "C", "D"}); err != nil {
		t.Fatal(err)
	}
	if got := client.currentSymbols(); !reflect.DeepEqual(got, []string{"A", "B"}) {
		t.Fatalf("overflow applied = %v", got)
	}
	quotes := receiveQuotes(t, feed)
	if len(quotes) != 4 {
		t.Fatalf("logical quotes = %d", len(quotes))
	}
	for _, quote := range quotes {
		if quote.Generation != 7 {
			t.Fatalf("visibility changed generation: %+v", quote)
		}
	}
	before := len(client.subscribed)
	client.reconnect()
	if err := feed.SetVisibleSymbols(ctx, []string{"A", "B", "C", "D"}); err != nil {
		t.Fatal(err)
	}
	if len(client.subscribed) != before {
		t.Fatal("identical visibility or SDK reconnect retried rejected symbols")
	}
}

func TestFailedVisibilityDoesNotChangeLaterPriorities(t *testing.T) {
	ctx := context.Background()
	snapshots := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"A": 10, "B": 20, "C": 30}, time.Now())}
	factory, getStream := streamFactoryFor(t, func(client *fakeStreamClient) { client.symbolLimit = 2 })
	feed := newFeedForTest(t, snapshots, factory, nil, nil)
	if err := feed.SetVisibleSymbols(ctx, []string{"C"}); err != nil {
		t.Fatal(err)
	}
	if err := feed.SetSymbols(ctx, []string{"A", "B", "C"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := feed.Start(ctx); err != nil {
		t.Fatal(err)
	}
	client := getStream()
	client.mu.Lock()
	client.unsubErrors = []error{errors.New("eviction failed")}
	client.mu.Unlock()
	if err := feed.SetVisibleSymbols(ctx, []string{"B"}); err == nil || !strings.Contains(err.Error(), "eviction failed") {
		t.Fatalf("visibility error = %v", err)
	}
	if err := feed.SetSymbols(ctx, []string{"A", "B", "C"}, 2); err != nil {
		t.Fatal(err)
	}
	if got := client.currentSymbols(); !reflect.DeepEqual(got, []string{"A", "C"}) {
		t.Fatalf("failed visibility leaked into next update: %v", got)
	}
}

func TestCanceledQueuedVisibilityDoesNotChangeLaterPriorities(t *testing.T) {
	ctx := context.Background()
	snapshots := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"A": 10, "B": 20, "C": 30, "D": 40}, time.Now())}
	factory, getStream := streamFactoryFor(t, func(client *fakeStreamClient) { client.symbolLimit = 2 })
	feed := newFeedForTest(t, snapshots, factory, nil, nil)
	if err := feed.SetVisibleSymbols(ctx, []string{"C"}); err != nil {
		t.Fatal(err)
	}
	if err := feed.SetSymbols(ctx, []string{"A", "B", "C"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := feed.Start(ctx); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}, 1), make(chan struct{})
	snapshots.mu.Lock()
	snapshots.entered, snapshots.release = entered, release
	snapshots.mu.Unlock()
	setDone := make(chan error, 1)
	go func() { setDone <- feed.SetSymbols(ctx, []string{"A", "B", "C", "D"}, 2) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("snapshot did not start")
	}
	visibilityCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	command := actor.NewCommand(visibilityCtx, 0, actor.SetVisibleSymbols, []string{"B"}, 0)
	feed.commands <- command
	// A later FIFO command proves the visibility request has reached the owner queue.
	if _, err := feed.Snapshot(ctx, false); err != nil {
		t.Fatal(err)
	}
	cancel()
	close(release)
	if err := <-setDone; err != nil {
		t.Fatal(err)
	}
	if err := feed.SetSymbols(ctx, []string{"A", "B", "C", "D"}, 3); err != nil {
		t.Fatal(err)
	}
	if got := getStream().currentSymbols(); !reflect.DeepEqual(got, []string{"A", "C"}) {
		t.Fatalf("canceled visibility leaked into next update: %v", got)
	}
}

func TestCanceledVisibilityResultDoesNotCommitPriority(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	command := actor.NewCommand(ctx, 11, actor.SetVisibleSymbols, []string{"B"}, 0)
	owner := feedOwner{lifecycle: feedStarted, visible: []string{"A"}, version: 7,
		active: &feedMutation{command: command, operationID: 11, kind: mutationVisibility, stage: mutationReconcile, visible: []string{"B"}}}
	cancel()
	owner.handleStreamResult(feedEvent{operationID: 11, streamKind: streamReconcile})
	if !reflect.DeepEqual(owner.visible, []string{"A"}) || owner.active != nil || owner.version != 7 {
		t.Fatalf("canceled visibility committed: %+v", owner)
	}
}

// TestCanceledReconcileAdoptsAppliedStreamState pins the C6 owner-side fix:
// when the caller cancels after the stream worker already subscribed symbols
// server-side, the owner still adopts the acknowledged set so incoming live
// quotes are not dropped at handleQuote.
func TestCanceledReconcileAdoptsAppliedStreamState(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	command := actor.NewCommand(ctx, 3, actor.SetSymbols, []string{"AAPL", "MSFT"}, 9)
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	aaplSnapshot := c.AssetQuote{Symbol: "AAPL", QuoteSource: c.QuoteSourceAlpaca}
	aaplSnapshot.QuotePrice.Price = 100
	snapshot := map[string]quoteEntry{
		"AAPL": {quote: aaplSnapshot},
		"MSFT": {quote: c.AssetQuote{Symbol: "MSFT", QuoteSource: c.QuoteSourceAlpaca}},
	}
	updates := make(chan c.QuoteUpdate, 2)
	outbound := mktfeed.NewCoalescingQueue[string, c.QuoteUpdate](updates, nil)
	t.Cleanup(outbound.Close)
	owner := feedOwner{
		feed:      &MktDataFeed{outbound: outbound},
		lifecycle: feedStarted, symbols: []string{"MSFT"}, version: 5,
		quotes: map[string]quoteEntry{"MSFT": {quote: c.AssetQuote{Symbol: "MSFT", QuoteSource: c.QuoteSourceAlpaca}}},
		active: &feedMutation{command: command, operationID: 3, kind: mutationSetSymbols, stage: mutationReconcile,
			symbols: []string{"AAPL", "MSFT"}, version: 9, snapshot: snapshot},
	}
	cancel()
	owner.handleStreamResult(feedEvent{operationID: 3, streamKind: streamReconcile, applied: []string{"AAPL", "MSFT"}})
	if owner.active != nil {
		t.Fatal("canceled mutation stayed active")
	}
	if !contains(owner.symbols, "AAPL") {
		t.Fatalf("symbols = %v; canceled reconcile dropped the applied symbol", owner.symbols)
	}
	if entry, ok := owner.quotes["AAPL"]; !ok || entry.quote.QuotePrice.Price != 100 {
		t.Fatalf("quotes[AAPL] = %+v (exists %t); snapshot template missing", entry, ok)
	}
	owner.handleQuote(stream.Quote{Symbol: "AAPL", BidPrice: 110, AskPrice: 112, Timestamp: stamp.Add(time.Second)})
	select {
	case update := <-updates:
		if update.Symbol != "AAPL" || update.QuotePrice.Price != 111 {
			t.Fatalf("live tick after cancel = %+v, want AAPL at 111", update)
		}
	case <-time.After(time.Second):
		t.Fatal("live tick for applied symbol was dropped after cancellation (C6)")
	}
}

func TestCanceledStartAfterConnectOrReconcileKeepsConnectedLifecycle(t *testing.T) {
	t.Run("connect succeeded before cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		command := actor.NewCommand(ctx, 1, actor.Start, nil, 0)
		owner := feedOwner{
			feed:      &MktDataFeed{},
			lifecycle: feedStarting,
			active:    &feedMutation{command: command, operationID: 1, kind: mutationStart, stage: mutationConnect},
		}
		cancel()
		owner.handleStreamResult(feedEvent{operationID: 1, streamKind: streamConnect})
		if owner.active != nil {
			t.Fatal("canceled Start mutation stayed active")
		}
		if owner.lifecycle != feedConnected || !owner.streamConnected {
			t.Fatalf("lifecycle = %v (streamConnected=%t), want feedConnected after connected stream", owner.lifecycle, owner.streamConnected)
		}
		if owner.generation != 1 {
			t.Fatalf("generation = %d, want 1", owner.generation)
		}
		if got := owner.feed.StreamingSymbols(); got == nil || len(got) != 0 {
			t.Fatalf("StreamingSymbols() = %#v, want non-nil empty slice", got)
		}
	})

	t.Run("reconcile applied before cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		command := actor.NewCommand(ctx, 2, actor.Start, nil, 0)
		aapl := c.AssetQuote{Symbol: "AAPL", QuoteSource: c.QuoteSourceAlpaca}
		aapl.QuotePrice.Price = 100
		owner := feedOwner{
			feed:      &MktDataFeed{},
			lifecycle: feedStarting,
			quotes:    map[string]quoteEntry{},
			active: &feedMutation{
				command: command, operationID: 2, kind: mutationStart, stage: mutationReconcile,
				symbols:  []string{"AAPL"},
				snapshot: map[string]quoteEntry{"AAPL": {quote: aapl}},
			},
		}
		cancel()
		owner.handleStreamResult(feedEvent{operationID: 2, streamKind: streamReconcile, applied: []string{"AAPL"}})
		if owner.active != nil {
			t.Fatal("canceled Start mutation stayed active")
		}
		if owner.lifecycle != feedConnected || !owner.streamConnected {
			t.Fatalf("lifecycle = %v (streamConnected=%t), want feedConnected after applied reconcile", owner.lifecycle, owner.streamConnected)
		}
		if owner.generation != 1 {
			t.Fatalf("generation = %d, want 1", owner.generation)
		}
		if got := owner.feed.StreamingSymbols(); !reflect.DeepEqual(got, []string{"AAPL"}) {
			t.Fatalf("StreamingSymbols() = %v, want [AAPL]", got)
		}
	})
}

func TestStartRecoversAfterTransientReconcileError(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 100}, stamp)}
	factory, getStream := streamFactoryFor(t, func(client *fakeStreamClient) {
		client.subscribeErrors = []error{errors.New("transient subscribe failure")}
	})
	updates := make(chan c.QuoteUpdate, 4)
	feed := newFeedForTest(t, snapshotClient, factory, updates, nil)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := feed.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "transient subscribe failure") {
		t.Fatalf("first Start() error = %v, want transient subscribe failure", err)
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatalf("retry Start() error = %v, want nil", err)
	}
	if got := feed.StreamingSymbols(); !reflect.DeepEqual(got, []string{"AAPL"}) {
		t.Fatalf("StreamingSymbols() after retry = %v, want [AAPL]", got)
	}
	client := getStream()
	if !reflect.DeepEqual(client.currentSymbols(), []string{"AAPL"}) {
		t.Fatalf("subscribed symbols after retry = %v, want [AAPL]", client.currentSymbols())
	}
	// Once Start succeeded, a second Start must still report already started.
	if err := feed.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "already started") {
		t.Fatalf("Start() after successful start = %v, want already started", err)
	}
	client.callbacks.quote(stream.Quote{Symbol: "AAPL", BidPrice: 102, AskPrice: 104, Timestamp: stamp.Add(time.Second)})
	select {
	case update := <-updates:
		if update.Symbol != "AAPL" || update.QuotePrice.Price != 103 {
			t.Fatalf("live update = %+v, want AAPL at 103", update)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for live tick after Start retry")
	}
}

func TestStartRecoversAndSetSymbolsReconcilesAfterPostConnectCancel(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 100, "MSFT": 200}, stamp)}
	subscribeStart := make(chan struct{}, 1)
	subscribeBlock := make(chan struct{})
	factory, getStream := streamFactoryFor(t, func(client *fakeStreamClient) {
		client.subscribeStart = subscribeStart
		client.subscribeBlock = subscribeBlock
	})
	updates := make(chan c.QuoteUpdate, 4)
	feed := newFeedForTest(t, snapshotClient, factory, updates, nil)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL"}, 1); err != nil {
		t.Fatal(err)
	}
	startCtx, cancel := context.WithCancel(context.Background())
	startDone := make(chan error, 1)
	go func() {
		startDone <- feed.Start(startCtx)
	}()
	<-subscribeStart
	cancel()
	close(subscribeBlock)
	if err := <-startDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Start() error = %v, want context.Canceled", err)
	}
	getStream().mu.Lock()
	getStream().subscribeBlock = nil
	getStream().mu.Unlock()
	if err := feed.SetSymbols(context.Background(), []string{"AAPL", "MSFT"}, 2); err != nil {
		t.Fatalf("SetSymbols() after post-connect cancel error = %v", err)
	}
	if !reflect.DeepEqual(getStream().currentSymbols(), []string{"AAPL", "MSFT"}) {
		t.Fatalf("SetSymbols did not reconcile live stream: %v", getStream().currentSymbols())
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatalf("retry Start() after post-connect cancel error = %v", err)
	}
	if got := feed.StreamingSymbols(); !reflect.DeepEqual(got, []string{"AAPL", "MSFT"}) {
		t.Fatalf("StreamingSymbols() = %v, want [AAPL MSFT]", got)
	}
}

// TestPartialSubscribeFailureKeepsStreamingAppliedSymbols pins the C6 fix
// end to end: a partially failed reconcile (some batches acknowledged, a
// later one rejected) must still stream the acknowledged symbols even though
// SetSymbols reported an error.
func TestPartialSubscribeFailureKeepsStreamingAppliedSymbols(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 10, "MSFT": 20, "NVDA": 30}, stamp)}
	factory, getStream := streamFactoryFor(t, func(client *fakeStreamClient) { client.symbolLimit = 2 })
	updates := make(chan c.QuoteUpdate, 4)
	feed := newFeedForTest(t, snapshotClient, factory, updates, nil)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	getStream().mu.Lock()
	// The fake pops one entry per SubscribeToQuotes call before its limit
	// check: batch [MSFT NVDA] hits the limit (nil), the [MSFT] split applies
	// (nil), and the [NVDA] split fails.
	getStream().subscribeErrors = []error{nil, nil, errors.New("subscribe failed")}
	getStream().mu.Unlock()
	if err := feed.SetSymbols(context.Background(), []string{"AAPL", "MSFT", "NVDA"}, 2); err == nil || !strings.Contains(err.Error(), "subscribe failed") {
		t.Fatalf("SetSymbols() error = %v, want subscribe failure", err)
	}
	client := getStream()
	if !reflect.DeepEqual(client.currentSymbols(), []string{"AAPL", "MSFT"}) {
		t.Fatalf("acknowledged subscriptions = %v, want [AAPL MSFT]", client.currentSymbols())
	}
	client.mu.Lock()
	client.subscribeErrors = nil
	client.mu.Unlock()
	client.callbacks.quote(stream.Quote{Symbol: "MSFT", BidPrice: 20, AskPrice: 22, Timestamp: stamp.Add(time.Second)})
	select {
	case update := <-updates:
		if update.Symbol != "MSFT" {
			t.Fatalf("update = %+v, want MSFT", update)
		}
	case <-time.After(time.Second):
		t.Fatal("applied symbol MSFT stopped streaming after partial failure (C6)")
	}
	client.callbacks.quote(stream.Quote{Symbol: "NVDA", BidPrice: 30, AskPrice: 32, Timestamp: stamp.Add(time.Second)})
	select {
	case update := <-updates:
		t.Fatalf("unexpected update for unapplied symbol: %+v", update)
	case <-time.After(50 * time.Millisecond):
	}
}

// TestSetSymbolsKeepsStreamingWhenSnapshotIsPartial pins P2: one unsupported
// ticker without a snapshot must not fail the batch nor block the stream for
// the valid symbols.
func TestSetSymbolsKeepsStreamingWhenSnapshotIsPartial(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 10, 0, 0, 0, time.UTC)
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 10}, stamp)}
	factory, getStream := streamFactoryFor(t, nil)
	feed := newFeedForTest(t, snapshotClient, factory, nil, nil)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL", "GARBAGE"}, 5); err != nil {
		t.Fatalf("SetSymbols() error = %v, want partial success", err)
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if client := getStream(); !reflect.DeepEqual(client.currentSymbols(), []string{"AAPL"}) {
		t.Errorf("acknowledged subscriptions = %v, want [AAPL] only", client.currentSymbols())
	}

	snapshotClient.setResult(snapshotsAt(map[string]float64{"AAPL": 10, "MSFT": 20}, stamp), nil)
	if err := feed.SetSymbols(context.Background(), []string{"AAPL", "GARBAGE", "MSFT"}, 6); err != nil {
		t.Fatalf("SetSymbols(grow) error = %v", err)
	}
	client := getStream()
	if !reflect.DeepEqual(client.subscribed[len(client.subscribed)-1], []string{"MSFT"}) {
		t.Errorf("stream subscribed %v, want only [MSFT] added", client.subscribed)
	}
	if !reflect.DeepEqual(client.currentSymbols(), []string{"AAPL", "MSFT"}) {
		t.Errorf("acknowledged subscriptions = %v, want [AAPL MSFT]", client.currentSymbols())
	}
	quotes, err := feed.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	if len(quotes) != 2 || quotes[0].Symbol != "AAPL" || quotes[1].Symbol != "MSFT" || quotes[1].Generation != 6 {
		t.Errorf("quotes = %+v, want AAPL and MSFT at generation 6", quotes)
	}
}

func TestStreamingSymbolsLifecycle(t *testing.T) {
	stamp := time.Date(2026, time.November, 3, 14, 30, 0, 0, time.UTC)
	snapshotClient := &fakeSnapshotClient{snapshots: snapshotsAt(map[string]float64{"AAPL": 10, "MSFT": 20}, stamp)}
	factory, getStream := streamFactoryFor(t, func(client *fakeStreamClient) { client.symbolLimit = 1 })
	feed := newFeedForTest(t, snapshotClient, factory, nil, nil)
	if got := feed.StreamingSymbols(); got != nil {
		t.Fatalf("StreamingSymbols before Start = %v, want nil", got)
	}
	if err := feed.SetSymbols(context.Background(), []string{"AAPL", "MSFT"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := feed.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := feed.StreamingSymbols(); !reflect.DeepEqual(got, []string{"AAPL"}) {
		t.Fatalf("StreamingSymbols after Start = %v, want [AAPL]", got)
	}
	// Evict AAPL by prioritizing MSFT.
	if err := feed.SetVisibleSymbols(context.Background(), []string{"MSFT"}); err != nil {
		t.Fatal(err)
	}
	if got := feed.StreamingSymbols(); !reflect.DeepEqual(got, []string{"MSFT"}) {
		t.Fatalf("StreamingSymbols after eviction = %v, want [MSFT]", got)
	}
	// Stream termination must publish a non-nil empty slice so Service releases coverage.
	getStream().terminated <- errors.New("connection lost")
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if got := feed.StreamingSymbols(); got != nil && len(got) == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("StreamingSymbols after termination = %v, want non-nil empty slice", feed.StreamingSymbols())
}
