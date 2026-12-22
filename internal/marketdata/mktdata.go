package mktdata

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	c "github.com/murphytalk/urphin/internal"

	"github.com/murphytalk/urphin/internal/marketdata/cache"
	mktfeed "github.com/murphytalk/urphin/internal/marketdata/mktfeed"
	alpacaFeed "github.com/murphytalk/urphin/internal/marketdata/mktfeed/alpaca"
	currencyRate "github.com/murphytalk/urphin/internal/marketdata/yahoo/monitor-currency-rates"
	price "github.com/murphytalk/urphin/internal/marketdata/yahoo/monitor-price"
	unaryClientYahoo "github.com/murphytalk/urphin/internal/marketdata/yahoo/unary"
)

type MktDataFeed = mktfeed.MktDataFeed
type MktDataConfig = mktfeed.MktDataConfig
type MktFeedFactory = mktfeed.MktFeedFactory

// Fundamental contains company identity and classification metadata.
type Fundamental = c.Fundamental

type MktData interface {
	Start(config mktfeed.MktDataConfig) error
	Stop() error
	Subscribe(symbols []string) (*Subscription, error)
	RegisterMktDataFeed(feedName c.QuoteSource, feed mktfeed.MktDataFeed)
	Status() map[c.QuoteSource]ProviderStatus
	LatestPrice(symbol string) (float64, bool)
	// Fundamental returns the latest company metadata for symbol.
	Fundamental(symbol string) (Fundamental, bool)
	// Fundamentals returns all company metadata ordered by ticker.
	Fundamentals() []Fundamental
}

// VisibleSubscriber attaches an ordered visible set atomically with logical subscriptions.
type VisibleSubscriber interface {
	SubscribeWithVisibility(symbols, visible []string) (*Subscription, error)
}

type MktFeedFactoryMap = mktfeed.MktFeedFactoryMap

// NewMktData creates an independent market-data service instance.
func NewMktData() MktData {
	return NewMktDataWithQuoteQueueSize(quoteChanSize)
}

// NewMktDataWithQuoteQueueSize sets the shared asset quote channel capacity.
// A nonpositive size uses the default.
func NewMktDataWithQuoteQueueSize(size int) MktData {
	return newService(nil, lifecycleNew, size)
}

// YahooGetLastPrices returns available prices keyed by symbol and an error for an incomplete batch.
func YahooGetLastPrices(ctx context.Context, symbols []string, cachePath string, randomMktData bool) (map[string]float64, error) {
	if len(symbols) == 0 {
		return map[string]float64{}, nil
	}

	slog.Info("Requesting Yahoo market-data quotes", "symbols", symbols)
	mktCache := cache.New(cachePath)
	yahooAPI := newYahooAPI(mktCache, randomMktData)
	defer yahooAPI.CloseIdleConnections()
	_, quotesBySymbol, err := yahooAPI.GetAssetQuotes(ctx, symbols)
	if err != nil {
		slog.Error("Yahoo one-shot market-data quote request failed", "error", err, "symbols", symbols)
		return nil, err
	}

	prices, err := lastPricesFromQuotes(symbols, quotesBySymbol)
	if err != nil {
		slog.Error("Yahoo one-shot market-data quote response was incomplete", "error", err, "symbols", symbols)
		return prices, err
	}
	slog.Info("Received Yahoo one-shot market-data quotes", "symbols", symbols)
	return prices, nil
}

// AlpacaGetPrices fetches one fresh Alpaca snapshot batch without starting a stream.
func AlpacaGetPrices(ctx context.Context, symbols []string, credentials c.KeySecretCfg) (map[string]float64, error) {
	return alpacaFeed.GetPrices(ctx, symbols, credentials)
}

// ================ private implementation details ================

const (
	errChanSize            = 5
	quoteChanSize          = 10
	yahooBaseURL           = "https://query1.finance.yahoo.com"
	yahooSessionRootURL    = "https://finance.yahoo.com"
	yahooSessionCrumbURL   = "https://query2.finance.yahoo.com"
	yahooSessionConsentURL = "https://consent.yahoo.com"
)

type lifecycleState uint8

const (
	lifecycleNew lifecycleState = iota
	lifecycleStarting
	lifecycleRunning
	lifecycleStopping
	lifecycleStopped
)

type ownerSnapshot struct {
	state       lifecycleState
	subscribers map[*Subscription]struct{}
	feeds       map[c.QuoteSource]mktfeed.MktDataFeed
	pending     map[c.QuoteSource]bool
	union       map[string]struct{}
}

type seedTarget struct {
	sub      *Subscription
	symbols  map[string]struct{}
	sequence uint64
}

type cleanupResult struct{ err error }

type registry struct {
	state       lifecycleState
	subscribers map[*Subscription]struct{}
	fxPairSet   map[string]struct{}
	indexSet    map[string]struct{}
	fxQuotes    map[string]c.AssetQuote
}

type Service struct {
	extraService
	mu              sync.RWMutex
	priceMu         sync.RWMutex
	prices          map[string]float64
	coveredSymbols  map[string]c.QuoteUpdate
	coverageChanged bool
	coverageSignal  chan struct{}
	reconcileCalls  int
	registry
	results    chan providerEvent
	prune      chan struct{}
	cleanup    chan cleanupResult
	done       chan struct{}
	stopOnce   sync.Once
	stopErr    error
	runStarted bool

	feeds          map[c.QuoteSource]*providerRuntime
	factories      MktFeedFactoryMap
	router         router
	fxRequests     chan []string
	fxPairRequests chan []string
	targetCurrency string
	ctx            context.Context
	cancel         context.CancelFunc
	workerCtx      context.Context
	workerCancel   context.CancelFunc
	chanError      chan error
	chanQuotes     chan c.QuoteUpdate
	chanRates      chan c.CurrencyRates
	currencyRates  c.MonitorCurrencyRate
	mktCache       c.Cache
	yahooAPI       *unaryClientYahoo.UnaryAPI

	startDone      chan error
	startingFeeds  map[c.QuoteSource]bool
	startErrors    []error
	cleanupStarted bool
	cleanupCause   error
	workers        sync.WaitGroup
}

func newService(feeds map[c.QuoteSource]mktfeed.MktDataFeed, state lifecycleState, quoteQueueSize int) *Service {
	if quoteQueueSize <= 0 {
		quoteQueueSize = quoteChanSize
	}
	m := &Service{
		extraService: newExtraService(),
		results:      make(chan providerEvent, 64),
		prune:        make(chan struct{}, 1),
		cleanup:      make(chan cleanupResult, 1),
		done:         make(chan struct{}),
		registry: registry{state: state, subscribers: make(map[*Subscription]struct{}),
			fxPairSet: make(map[string]struct{}), indexSet: make(map[string]struct{}), fxQuotes: make(map[string]c.AssetQuote)},
		feeds:          make(map[c.QuoteSource]*providerRuntime),
		prices:         make(map[string]float64),
		coveredSymbols: make(map[string]c.QuoteUpdate),
		coverageSignal: make(chan struct{}, 1),
		factories:      MktFeedFactoryMap{c.QuoteSourceAlpaca: alpacaFactory},
		router:         newRouter(quoteQueueSize),
		chanError:      make(chan error, errChanSize), chanQuotes: make(chan c.QuoteUpdate, quoteQueueSize),
		chanRates:      make(chan c.CurrencyRates, quoteChanSize),
		fxRequests:     make(chan []string, quoteChanSize),
		fxPairRequests: make(chan []string, quoteChanSize),
	}
	m.workerCtx, m.workerCancel = context.WithCancel(context.Background())
	for source, feed := range feeds {
		m.addProvider(source, feed)
	}
	// P4.5: the ingress loop starts lazily on Start() so an instance that is
	// never started leaks no goroutine. States other than lifecycleNew are
	// test constructions whose loops must run immediately.
	if state != lifecycleNew {
		m.runStarted = true
		go m.run()
	}
	return m
}

// ensureRunLocked starts the ingress loop once; callers hold Service.mu.
func (o *Service) ensureRunLocked() {
	if o.runStarted || o.state == lifecycleStopping || o.state == lifecycleStopped {
		return
	}
	o.runStarted = true
	go o.run()
}

func (m *Service) Start(config mktfeed.MktDataConfig) error {
	started := time.Now()
	slog.Debug("Starting market-data service", "target_currency", config.TargetCurrency, "fx_pair_count", len(config.FxPairs))
	m.mu.Lock()
	config = cloneMktDataConfig(config)
	// The ingress loop must run before start(): a failed start completes via
	// beginCleanup, whose result only a running loop (or a never-started
	// Stop) can consume to close done.
	m.ensureRunLocked()
	fxPairs, err := m.start(config)
	request := m.fxRequestFor(fxPairs)
	startDone := m.startDone
	m.mu.Unlock()
	if err != nil {
		return err
	}
	m.sendFxPairRates(request)
	err = <-startDone
	if err == nil {
		err = m.startExtra(config)
	}
	slog.Debug("Market-data service startup completed", "duration", time.Since(started), "error", err)
	return err
}

// startExtra runs after the provider startup acknowledgements. Cleanup waits
// for it before releasing any resources borrowed from the primary feeds.
func (m *Service) startExtra(config MktDataConfig) error {
	m.mu.Lock()
	if m.state != lifecycleRunning {
		m.mu.Unlock()
		return errors.New("market data service stopped during startup")
	}
	m.workers.Add(1)
	m.mu.Unlock()
	defer m.workers.Done()
	m.startExtraMktFeed(config)
	return m.ctx.Err()
}

func (m *Service) RegisterMktDataFeed(source c.QuoteSource, feed mktfeed.MktDataFeed) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.registerFeed(source, feed)
}

func (m *Service) Status() map[c.QuoteSource]ProviderStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	status := make(map[c.QuoteSource]ProviderStatus, len(m.feeds))
	for source, provider := range m.feeds {
		status[source] = provider.status()
	}
	return status
}

func (m *Service) Stop() error {
	m.stopOnce.Do(func() {
		m.mu.Lock()
		m.beginCleanup(nil)
		m.mu.Unlock()
		<-m.done
	})
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.stopErr
}

func cloneMktDataConfig(config mktfeed.MktDataConfig) mktfeed.MktDataConfig {
	config.FxPairs = slices.Clone(config.FxPairs)
	config.Index = slices.Clone(config.Index)
	if config.Cfg != nil {
		clone := *config.Cfg
		clone.App.FxPairs = slices.Clone(config.Cfg.App.FxPairs)
		clone.App.Index = slices.Clone(config.Cfg.App.Index)
		clone.Postgres = maps.Clone(config.Cfg.Postgres)
		config.Cfg = &clone
	}
	return config
}

func newYahooPriceFeed(config mktfeed.MktDataConfig, ctx context.Context, api *unaryClientYahoo.UnaryAPI, errors chan error, quotes chan c.QuoteUpdate, requests chan []string) MktDataFeed {
	return price.NewMonitorPriceYahoo(price.Config{
		Ctx:                      ctx,
		UnaryAPI:                 api,
		ChanError:                errors,
		ChanUpdateAssetQuote:     quotes,
		ChanRequestCurrencyRates: requests,
	}, price.WithRefreshInterval(config.RefreshInterval))
}

func newYahooCurrencyRateMonitor(config mktfeed.MktDataConfig, ctx context.Context, api *unaryClientYahoo.UnaryAPI, mktCache c.Cache, errors chan error, updates chan c.CurrencyRates, requests, pairRequests chan []string) c.MonitorCurrencyRate {
	monitor := currencyRate.NewMonitorCurrencyRateYahoo(currencyRate.Config{
		Ctx:                      ctx,
		UnaryAPI:                 api,
		ChanUpdateCurrencyRates:  updates,
		ChanRequestCurrencyRates: requests,
		ChanRequestCurrencyPairs: pairRequests,
		ChanError:                errors,
		Cache:                    mktCache,
	})
	monitor.SetTargetCurrency(config.TargetCurrency)
	return monitor
}

func alpacaFactory(mktCfg mktfeed.MktDataConfig, ctx context.Context, chanError chan error, chanQuotes chan c.QuoteUpdate) (mktfeed.MktDataFeed, error) {
	credentials := mktCfg.Cfg.Alpaca
	if credentials.Key == "" || credentials.Secret == "" {
		return nil, fmt.Errorf("Alpaca market data feed not registered: both API key and secret are required")
	}

	return alpacaFeed.NewMktDataFeed(alpacaFeed.Config{
		Ctx:                  ctx,
		Credentials:          credentials,
		ChanError:            chanError,
		ChanUpdateAssetQuote: chanQuotes,
	})
}

func (o *Service) run() {
	defer close(o.done)
	for {
		select {
		case event := <-o.results:
			o.mu.Lock()
			o.handleProviderEvent(event)
			o.mu.Unlock()
		case <-o.prune:
			o.mu.Lock()
			union := o.routingUnion()
			o.router.prune(union)
			o.mu.Unlock()
		case result := <-o.cleanup:
			o.mu.Lock()
			o.finishCleanup(result.err)
			o.mu.Unlock()
			return
		case update := <-o.chanQuotes:
			o.mu.Lock()
			o.handleQuote(update.QuoteSource, update)
			for range len(o.chanQuotes) {
				select {
				case next := <-o.chanQuotes:
					o.handleQuote(next.QuoteSource, next)
				default:
				}
			}
			o.flushCoverageChange()
			o.mu.Unlock()
		case <-o.coverageSignal:
			o.mu.Lock()
			o.syncStreamedCoverage()
			o.flushCoverageChange()
			o.mu.Unlock()
		case rates := <-o.chanRates:
			o.mu.Lock()
			o.handleRates(rates)
			o.mu.Unlock()
		case err := <-o.chanError:
			if err != nil {
				slog.Error("Market-data feed error", "error", err)
			}
			o.mu.Lock()
			o.syncStreamedCoverage()
			o.flushCoverageChange()
			o.mu.Unlock()
		}
	}
}

func (o *Service) notifyCoverageChanged() {
	select {
	case o.coverageSignal <- struct{}{}:
	default:
	}
}

func (o *Service) addProvider(source c.QuoteSource, feed mktfeed.MktDataFeed) {
	provider := &providerRuntime{
		feed: feed, kick: make(chan struct{}, 1),
	}
	o.feeds[source] = provider
	feed.SetQuoteUpdates(o.chanQuotes)
	if notifier, ok := feed.(mktfeed.StreamCoverageNotifier); ok {
		notifier.SetCoverageChanged(o.notifyCoverageChanged)
	}
	o.workers.Add(1)
	go o.runProvider(source, provider)
}

// start runs with Service.mu held; the initial FX request is returned so the
// caller sends it after unlocking — a bounded queue wait must never stall
// quote delivery (Step 1 item 14).
func (o *Service) start(config mktfeed.MktDataConfig) ([]string, error) {
	if o.state != lifecycleNew {
		if o.state == lifecycleStopped || o.state == lifecycleStopping {
			return nil, errors.New("market data service already stopped")
		}
		return nil, errors.New("market data service already started")
	}
	o.state = lifecycleStarting
	o.startDone = make(chan error, 1)
	config.TargetCurrency = strings.ToUpper(strings.TrimSpace(config.TargetCurrency))
	if config.TargetCurrency == "" {
		config.TargetCurrency = "USD"
	}
	if config.RefreshInterval <= 0 {
		config.RefreshInterval = 30 * time.Second
	}
	o.targetCurrency = config.TargetCurrency
	o.ctx, o.cancel = context.WithCancel(o.workerCtx)
	o.fxPairSet = make(map[string]struct{}, len(config.FxPairs))
	o.fxQuotes = make(map[string]c.AssetQuote, len(config.FxPairs))
	for _, pair := range config.FxPairs {
		from, to, ok := c.ParseCurrencyPair(pair)
		if !ok {
			slog.Warn("Skipping invalid FX pair", "pair", pair)
		} else {
			o.fxPairSet[from+to] = struct{}{}
		}
	}
	o.indexSet = make(map[string]struct{}, len(config.Index))
	for _, symbol := range config.Index {
		if symbol = strings.TrimSpace(symbol); symbol != "" {
			o.indexSet[symbol] = struct{}{}
		}
	}
	o.mktCache = cache.New(config.CachePath)
	o.yahooAPI = newYahooAPI(o.mktCache, config.RandomMktData)

	o.currencyRates = newYahooCurrencyRateMonitor(config, o.ctx, o.yahooAPI, o.mktCache, o.chanError, o.chanRates, o.fxRequests, o.fxPairRequests)
	if config.RandomMktData {
		slog.Info("Selected equity market-data feed", "source", "random")
	} else {
		regExtendedMktFeedFactories(o.factories)
		source := c.QuoteSourceYahoo
		if config.Cfg != nil && config.Cfg.App.MktDataFeed != "" {
			source = config.Cfg.App.MktDataFeed
		}
		if source != c.QuoteSourceYahoo && o.feeds[source] == nil {
			factory := o.factories[source]
			if factory == nil {
				slog.Warn("Using Yahoo for equities because the configured feed is unregistered", "source", source)
				source = c.QuoteSourceYahoo
			} else {
				feed, err := factory(config, o.ctx, o.chanError, o.chanQuotes)
				if err != nil {
					o.beginCleanup(fmt.Errorf("failed to create market-data feed %s: %w", source, err))
					return nil, nil
				}
				o.addProvider(source, feed)
			}
		}
		slog.Info("Selected equity market-data feed", "source", source)
	}
	if o.feeds[c.QuoteSourceYahoo] == nil {
		o.addProvider(c.QuoteSourceYahoo, newYahooPriceFeed(config, o.ctx, o.yahooAPI, o.chanError, o.chanQuotes, o.fxRequests))
	}
	if err := o.currencyRates.Start(); err != nil {
		o.beginCleanup(fmt.Errorf("start Yahoo currency-rate monitor: %w", err))
		return nil, nil
	}
	fxPairs := cloneSymbols(o.fxPairSet)

	o.startingFeeds = make(map[c.QuoteSource]bool, len(o.feeds))
	o.reconcileProviders(o.sources(), nil, true)
	if len(o.startingFeeds) == 0 {
		o.completeStart()
	}
	return fxPairs, nil
}

func (o *Service) completeStart() {
	if o.state != lifecycleStarting || len(o.startingFeeds) != 0 {
		return
	}
	if len(o.startErrors) != 0 {
		o.beginCleanup(errors.Join(o.startErrors...))
		return
	}
	o.state = lifecycleRunning
	o.startDone <- nil
	o.startDone = nil
}

func (o *Service) registerFeed(source c.QuoteSource, feed mktfeed.MktDataFeed) {
	if o.state == lifecycleStopping || o.state == lifecycleStopped || feed == nil {
		return
	}
	if o.feeds[source] != nil {
		slog.Warn("Market-data feed already registered", "source", source)
		return
	}
	o.addProvider(source, feed)
	if o.state == lifecycleStarting || o.state == lifecycleRunning {
		o.reconcileProviders([]c.QuoteSource{source}, nil, true)
	}
}

func (o *Service) beginCleanup(cause error) {
	if o.cleanupStarted {
		if cause != nil {
			o.cleanupCause = errors.Join(o.cleanupCause, cause)
		}
		return
	}
	o.cleanupStarted = true
	o.cleanupCause = cause
	o.state = lifecycleStopping
	runStarted := o.runStarted
	o.extraService.closeSubscriptions()
	for sub := range o.subscribers {
		sub.closeLocked()
		delete(o.subscribers, sub)
	}
	cleanupStarted := time.Now()
	slog.Debug("market data cleanup started", "feeds", len(o.feeds), "error", cause)
	if o.cancel != nil {
		o.cancel()
	}
	if o.workerCancel != nil {
		o.workerCancel()
	}
	feeds := make([]mktfeed.MktDataFeed, 0, len(o.feeds))
	for _, source := range o.sources() {
		feeds = append(feeds, o.feeds[source].feed)
	}
	rates, api := o.currencyRates, o.yahooAPI
	go func() {
		workersStarted := time.Now()
		slog.Debug("market data cleanup waiting for provider workers")
		o.workers.Wait()
		slog.Debug("market data provider workers stopped", "duration", time.Since(workersStarted))
		var errs []error
		if err := o.extraService.close(); err != nil {
			errs = append(errs, err)
		}
		for _, feed := range feeds {
			feedStarted := time.Now()
			slog.Debug("stopping market data provider feed", "feed_type", fmt.Sprintf("%T", feed))
			if err := feed.Stop(); err != nil {
				errs = append(errs, fmt.Errorf("stop market-data feed: %w", err))
			}
			slog.Debug("market data provider feed stopped", "feed_type", fmt.Sprintf("%T", feed), "duration", time.Since(feedStarted))
		}
		if rates != nil {
			ratesStarted := time.Now()
			slog.Debug("stopping Yahoo currency-rate monitor")
			if err := rates.Stop(); err != nil {
				errs = append(errs, fmt.Errorf("stop Yahoo currency-rate monitor: %w", err))
			}
			slog.Debug("Yahoo currency-rate monitor stopped", "duration", time.Since(ratesStarted))
		}
		if api != nil {
			slog.Debug("closing Yahoo HTTP client")
			api.CloseIdleConnections()
		}
		cleanupErr := errors.Join(errs...)
		slog.Debug("market data cleanup completed", "duration", time.Since(cleanupStarted), "error", cleanupErr)
		if runStarted {
			o.cleanup <- cleanupResult{err: cleanupErr}
			return
		}
		// The loop never started, so nothing consumes o.cleanup: finish the
		// transition here and release a Stop-before-Start caller.
		o.mu.Lock()
		o.finishCleanup(cleanupErr)
		o.mu.Unlock()
		close(o.done)
	}()
}

func (o *Service) finishCleanup(err error) {
	if o.state != lifecycleStopping {
		return
	}
	o.state = lifecycleStopped
	o.stopErr = err
	if o.startDone != nil {
		startErr := err
		if o.cleanupCause != nil {
			startErr = errors.Join(o.cleanupCause, err)
		} else if startErr == nil {
			startErr = errors.New("market data service stopped during startup")
		}
		o.startDone <- startErr
		o.startDone = nil
	}
}

// deliverQuote parks the update in the subscription's coalescing mailbox
// instead of draining the update channel: the mailbox pump is the only sender
// on sub.updates, so a concurrent reader can never interleave with delivery
// and observe an older tick after a newer one (C3).
func deliverQuote(sub *Subscription, quote c.QuoteUpdate, symbols map[string]struct{}) {
	symbol := quoteSymbol(quote)
	if symbol == "" {
		return
	}
	if _, subscribed := symbols[symbol]; !subscribed {
		return
	}
	quote.Symbol = symbol
	sub.outbound.Deliver(symbol, quote.Clone())
}

func cloneSymbols(symbols map[string]struct{}) []string {
	return slices.Sorted(maps.Keys(symbols))
}

func lastPricesFromQuotes(symbols []string, quotesBySymbol map[string]*c.AssetQuote) (map[string]float64, error) {
	prices := make(map[string]float64, len(symbols))
	var missingErr error
	for _, symbol := range symbols {
		quote, exists := quotesBySymbol[symbol]
		if !exists || quote == nil {
			if missingErr == nil {
				missingErr = fmt.Errorf("Yahoo returned no quote for ticker %q", symbol)
			}
			continue
		}
		prices[symbol] = quote.QuotePrice.Price
	}

	return prices, missingErr
}

func newYahooAPI(mktCache c.Cache, randomMktData bool) *unaryClientYahoo.UnaryAPI {
	return unaryClientYahoo.NewUnaryAPI(yahooAPIConfig(mktCache, randomMktData))
}

// NewYahooUnaryAPI opens a one-shot client with the application's Yahoo session settings.
func NewYahooUnaryAPI(cachePath string, randomMktData bool) *unaryClientYahoo.UnaryAPI {
	return newYahooAPI(cache.New(cachePath), randomMktData)
}

func yahooAPIConfig(mktCache c.Cache, randomMktData bool) unaryClientYahoo.Config {
	return unaryClientYahoo.Config{
		BaseURL:           yahooBaseURL,
		SessionRootURL:    yahooSessionRootURL,
		SessionCrumbURL:   yahooSessionCrumbURL,
		SessionConsentURL: yahooSessionConsentURL,
		Cache:             mktCache,
		RandomMktData:     randomMktData,
	}
}
