package monitorCurrencyRate

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/marketdata/yahoo/unary"
)

const (
	// cacheKeyCurrencyRate namespaces a single from -> to currency rate so
	// overlapping currencies are shared across instances regardless of the full
	// set requested. v2 refetches old entries that lack previous close.
	cacheKeyCurrencyRate = "yahoo:currency-rate:v2:"
	// ttlCurrencyRates is kept short since exchange rates drift continuously.
	ttlCurrencyRates = time.Hour
	commandQueueSize = 32
	// fxRetryBaseDelay starts the exponential backoff for failed FX requests.
	fxRetryBaseDelay = 30 * time.Second
	// fxRetryMaxDelay caps the exponential backoff so permanent failures keep
	// retrying at a bounded rate instead of going silent.
	fxRetryMaxDelay = 15 * time.Minute
)

var errMonitorStopped = errors.New("Yahoo currency-rate monitor stopped")

// currencyRateKey builds the cache key for a single from -> to currency rate.
func currencyRateKey(fromCurrency, toCurrency string) string {
	return cacheKeyCurrencyRate + toCurrency + ":" + fromCurrency
}

type commandKind uint8

const (
	startCommand commandKind = iota
	setTargetCommand
	stopCommand
)

type command struct {
	kind   commandKind
	target string
	reply  chan error
}

type rateFetch struct {
	id         uint64
	targetID   uint64
	target     string
	currencies []string
	pairs      []string
	publish    bool
	waiters    []chan error
	cancel     context.CancelFunc
}

type rateCache struct {
	rates     c.CurrencyRates
	expiresAt map[string]time.Time
	ttl       time.Duration
}

func newRateCache(ttl time.Duration) rateCache {
	return rateCache{rates: make(c.CurrencyRates), expiresAt: make(map[string]time.Time), ttl: ttl}
}

func (cache *rateCache) has(key string, now time.Time) bool {
	if _, exists := cache.rates[key]; !exists {
		delete(cache.expiresAt, key)
		return false
	}
	expiresAt, exists := cache.expiresAt[key]
	if !exists || !now.Before(expiresAt) {
		delete(cache.rates, key)
		delete(cache.expiresAt, key)
		return false
	}
	return true
}

func (cache *rateCache) store(rates c.CurrencyRates, now time.Time) {
	expiresAt := now.Add(cache.ttl)
	for key, rate := range rates {
		cache.rates[key] = rate
		cache.expiresAt[key] = expiresAt
	}
}

func (cache *rateCache) snapshot(now time.Time) c.CurrencyRates {
	for key := range cache.rates {
		cache.has(key, now)
	}
	return maps.Clone(cache.rates)
}

type fetchResult struct {
	id               uint64
	targetID         uint64
	rates            c.CurrencyRates
	pairRates        c.CurrencyRates
	failedCurrencies []string
	failedPairs      []string
	err              error
}

// retryEntry tracks the backoff state of one failed currency or pair.
type retryEntry struct {
	attempts    int
	nextAttempt time.Time
}

// MonitorCurrencyRateYahoo owns all target and rate-cache state in one loop.
type MonitorCurrencyRateYahoo struct {
	ctx      context.Context
	cancel   context.CancelFunc
	commands chan command
	done     chan struct{}

	unaryAPI                 *unary.UnaryAPI
	cache                    c.Cache
	chanUpdateCurrencyRates  chan c.CurrencyRates
	chanRequestCurrencyRates chan []string
	chanRequestCurrencyPairs chan []string
	chanError                chan error
	retryBaseDelay           time.Duration
	retryMaxDelay            time.Duration
	rateTTL                  time.Duration
	stopOnce                 sync.Once
	stopErr                  error
}

// Config contains the required configuration for the Yahoo monitor.
type Config struct {
	Ctx                      context.Context
	UnaryAPI                 *unary.UnaryAPI
	ChanUpdateCurrencyRates  chan c.CurrencyRates
	ChanRequestCurrencyRates chan []string
	ChanRequestCurrencyPairs chan []string
	ChanError                chan error
	Cache                    c.Cache
	// retryBaseDelay and rateTTL pace scheduled retries and in-memory rate
	// expiry; zero selects the production defaults. Test-only hooks.
	retryBaseDelay time.Duration
	rateTTL        time.Duration
}

// NewMonitorCurrencyRateYahoo creates a Yahoo currency-rate owner.
func NewMonitorCurrencyRateYahoo(config Config) *MonitorCurrencyRateYahoo {
	ctx := config.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	retryBase := config.retryBaseDelay
	if retryBase <= 0 {
		retryBase = fxRetryBaseDelay
	}
	rateTTL := config.rateTTL
	if rateTTL <= 0 {
		rateTTL = ttlCurrencyRates
	}
	monitor := &MonitorCurrencyRateYahoo{
		ctx: ctx, cancel: cancel, commands: make(chan command, commandQueueSize), done: make(chan struct{}),
		unaryAPI: config.UnaryAPI, cache: config.Cache,
		chanUpdateCurrencyRates:  config.ChanUpdateCurrencyRates,
		chanRequestCurrencyRates: config.ChanRequestCurrencyRates,
		chanRequestCurrencyPairs: config.ChanRequestCurrencyPairs,
		chanError:                config.ChanError,
		retryBaseDelay:           retryBase, retryMaxDelay: fxRetryMaxDelay, rateTTL: rateTTL,
	}
	go monitor.run()
	return monitor
}

func (m *MonitorCurrencyRateYahoo) Start() error {
	return m.call(command{kind: startCommand})
}

func (m *MonitorCurrencyRateYahoo) SetTargetCurrency(targetCurrency string) {
	_ = m.call(command{kind: setTargetCommand, target: targetCurrency})
}

// Stop cancels and joins the owner and its active request.
func (m *MonitorCurrencyRateYahoo) Stop() error {
	m.stopOnce.Do(func() {
		err := m.call(command{kind: stopCommand})
		<-m.done
		if !errors.Is(err, errMonitorStopped) && !errors.Is(err, context.Canceled) {
			m.stopErr = err
		}
	})
	return m.stopErr
}

func (m *MonitorCurrencyRateYahoo) call(cmd command) error {
	cmd.reply = make(chan error, 1)
	select {
	case m.commands <- cmd:
	case <-m.done:
		return errMonitorStopped
	case <-m.ctx.Done():
		return m.ctx.Err()
	}
	select {
	case err := <-cmd.reply:
		return err
	case <-m.done:
		return errMonitorStopped
	case <-m.ctx.Done():
		return m.ctx.Err()
	}
}

type rateOwner struct {
	monitor             *MonitorCurrencyRateYahoo
	targetID            uint64
	targetCurrency      string
	currencyRateCache   rateCache
	pairRateCache       rateCache
	requestedCurrencies map[string]struct{}
	pendingCurrencies   map[string]struct{}
	requestedPairs      map[string]struct{}
	pendingPairs        map[string]struct{}
	retryCurrencies     map[string]*retryEntry
	retryPairs          map[string]*retryEntry
	retryTimer          *time.Timer
	refreshTimer        *time.Timer
	pendingPublish      bool
	pendingWaiters      []chan error
	active              *rateFetch
	nextID              uint64
	started             bool
	results             chan fetchResult
	workers             sync.WaitGroup
	pendingUpdate       c.CurrencyRates
	pendingErrors       []error
}

func (m *MonitorCurrencyRateYahoo) run() {
	defer close(m.done)
	owner := &rateOwner{
		monitor: m, currencyRateCache: newRateCache(m.rateTTL), pairRateCache: newRateCache(m.rateTTL),
		requestedCurrencies: make(map[string]struct{}), pendingCurrencies: make(map[string]struct{}),
		requestedPairs: make(map[string]struct{}), pendingPairs: make(map[string]struct{}),
		retryCurrencies: make(map[string]*retryEntry), retryPairs: make(map[string]*retryEntry),
		results: make(chan fetchResult, 1),
	}
	// Periodic tick retries failed currencies/pairs at a bounded rate even
	// when no new external requests arrive.
	retryTick := time.NewTicker(fxRetryBaseDelay)
	defer retryTick.Stop()
	for {
		var requests <-chan []string
		var pairRequests <-chan []string
		if owner.started {
			requests = m.chanRequestCurrencyRates
			pairRequests = m.chanRequestCurrencyPairs
		}
		var updates chan c.CurrencyRates
		if owner.pendingUpdate != nil {
			updates = m.chanUpdateCurrencyRates
		}
		var errorUpdates chan error
		var nextError error
		if len(owner.pendingErrors) > 0 {
			errorUpdates = m.chanError
			nextError = owner.pendingErrors[0]
		}
		var retryC, refreshC <-chan time.Time
		if owner.retryTimer != nil {
			retryC = owner.retryTimer.C
		}
		if owner.refreshTimer != nil {
			refreshC = owner.refreshTimer.C
		}

		select {
		case <-m.ctx.Done():
			owner.shutdown(m.ctx.Err())
			return
		case cmd := <-m.commands:
			if owner.handle(cmd) {
				owner.shutdown(errMonitorStopped)
				m.cancel()
				return
			}
		case currencies := <-requests:
			owner.request(currencies)
		case pairs := <-pairRequests:
			owner.requestPairs(pairs)
		case result := <-owner.results:
			owner.finish(result)
		case <-retryC:
			owner.retryTimer = nil
			now := time.Now()
			owner.retryDue(now)
			owner.startNext()
			owner.scheduleRetry()
		case <-refreshC:
			owner.refreshTimer = nil
			owner.refreshExpired(time.Now())
		case <-retryTick.C:
			owner.scheduleRetry()
		case updates <- owner.pendingUpdate:
			owner.pendingUpdate = nil
		case errorUpdates <- nextError:
			owner.pendingErrors = owner.pendingErrors[1:]
		}
	}
}

func (owner *rateOwner) handle(cmd command) bool {
	switch cmd.kind {
	case startCommand:
		if owner.started {
			owner.reply(cmd.reply, errors.New("monitor already started"))
			return false
		}
		if owner.targetCurrency == "" {
			owner.targetCurrency = "USD"
		}
		owner.started = true
		owner.reply(cmd.reply, nil)
	case setTargetCommand:
		owner.setTarget(cmd.target, cmd.reply)
	case stopCommand:
		owner.reply(cmd.reply, nil)
		return true
	}
	return false
}

func (owner *rateOwner) setTarget(target string, reply chan error) {
	owner.retryDue(time.Now())
	publish := owner.pendingPublish
	owner.targetID++
	owner.targetCurrency = target
	owner.currencyRateCache = newRateCache(owner.monitor.rateTTL)
	owner.pendingUpdate = nil
	owner.pendingPublish = false
	if owner.active != nil {
		publish = publish || owner.active.publish
		owner.pendingWaiters = append(owner.pendingWaiters, owner.active.waiters...)
		owner.active.waiters = nil
		owner.active.cancel()
	}
	owner.pendingPublish = publish
	for currency := range owner.requestedCurrencies {
		owner.pendingCurrencies[currency] = struct{}{}
	}
	for pair := range owner.requestedPairs {
		owner.pendingPairs[pair] = struct{}{}
	}
	owner.pendingWaiters = append(owner.pendingWaiters, reply)
	owner.scheduleRefresh(time.Now())
	owner.startNext()
}

func (owner *rateOwner) request(currencies []string) {
	owner.retryDue(time.Now())
	for _, currency := range currencies {
		if currency == "" {
			continue
		}
		owner.requestedCurrencies[currency] = struct{}{}
		if owner.currencyRateCache.has(currency, time.Now()) {
			continue
		}
		if owner.active != nil && owner.active.targetID == owner.targetID && slices.Contains(owner.active.currencies, currency) {
			owner.active.publish = true
			continue
		}
		owner.pendingCurrencies[currency] = struct{}{}
		owner.pendingPublish = true
	}
	owner.startNext()
}

func (owner *rateOwner) requestPairs(pairs []string) {
	owner.retryDue(time.Now())
	for _, pair := range pairs {
		from, to, ok := c.ParseCurrencyPair(pair)
		if !ok || from == to {
			continue
		}
		pair = from + to
		owner.requestedPairs[pair] = struct{}{}
		if owner.pairRateCache.has(pair, time.Now()) {
			continue
		}
		if owner.active != nil && slices.Contains(owner.active.pairs, pair) {
			owner.active.publish = true
			continue
		}
		owner.pendingPairs[pair] = struct{}{}
		owner.pendingPublish = true
	}
	owner.startNext()
}

// retryDue moves entries whose backoff elapsed back into the pending queues.
func (owner *rateOwner) retryDue(now time.Time) {
	for currency, entry := range owner.retryCurrencies {
		if now.Before(entry.nextAttempt) {
			continue
		}
		delete(owner.retryCurrencies, currency)
		if owner.currencyRateCache.has(currency, now) {
			continue
		}
		owner.pendingCurrencies[currency] = struct{}{}
	}
	for pair, entry := range owner.retryPairs {
		if now.Before(entry.nextAttempt) {
			continue
		}
		delete(owner.retryPairs, pair)
		if owner.pairRateCache.has(pair, now) {
			continue
		}
		owner.pendingPairs[pair] = struct{}{}
	}
	if len(owner.pendingCurrencies) > 0 || len(owner.pendingPairs) > 0 {
		owner.pendingPublish = true
	}
}

// deferRetry schedules one failed symbol for a later attempt with exponential
// backoff. Retries are unlimited but rate-capped so permanent failures keep
// retrying at a bounded rate instead of blocking healthy symbols.
func (owner *rateOwner) deferRetry(entries map[string]*retryEntry, key string, now time.Time) {
	entry, exists := entries[key]
	if !exists {
		entry = &retryEntry{}
	}
	entry.attempts++
	delay := owner.monitor.retryBaseDelay
	for i := 1; i < entry.attempts && delay < owner.monitor.retryMaxDelay; i++ {
		delay *= 2
	}
	entry.nextAttempt = now.Add(min(delay, owner.monitor.retryMaxDelay))
	entries[key] = entry
}

func (owner *rateOwner) scheduleRetry() {
	if owner.retryTimer != nil {
		owner.retryTimer.Stop()
		owner.retryTimer = nil
	}
	var earliest time.Time
	for _, entry := range owner.retryCurrencies {
		if earliest.IsZero() || entry.nextAttempt.Before(earliest) {
			earliest = entry.nextAttempt
		}
	}
	for _, entry := range owner.retryPairs {
		if earliest.IsZero() || entry.nextAttempt.Before(earliest) {
			earliest = entry.nextAttempt
		}
	}
	if earliest.IsZero() {
		return
	}
	owner.retryTimer = time.NewTimer(max(time.Until(earliest), 0))
}

// refreshExpired re-requests every configured symbol so expired in-memory
// rates are refreshed without new external traffic. Expired quotes are only
// replaced, never zeroed: consumers keep the last known value until a fresh
// rate arrives.
func (owner *rateOwner) refreshExpired(now time.Time) {
	if len(owner.requestedCurrencies) > 0 {
		owner.request(slices.Sorted(maps.Keys(owner.requestedCurrencies)))
	}
	if len(owner.requestedPairs) > 0 {
		owner.requestPairs(slices.Sorted(maps.Keys(owner.requestedPairs)))
	}
	owner.scheduleRefresh(now)
}

func (owner *rateOwner) scheduleRefresh(now time.Time) {
	if owner.refreshTimer != nil {
		owner.refreshTimer.Stop()
		owner.refreshTimer = nil
	}
	var earliest time.Time
	for _, at := range owner.currencyRateCache.expiresAt {
		if earliest.IsZero() || at.Before(earliest) {
			earliest = at
		}
	}
	for _, at := range owner.pairRateCache.expiresAt {
		if earliest.IsZero() || at.Before(earliest) {
			earliest = at
		}
	}
	if earliest.IsZero() {
		return
	}
	owner.refreshTimer = time.NewTimer(max(earliest.Sub(now), 0))
}

func (owner *rateOwner) startNext() {
	if owner.active != nil {
		return
	}
	if len(owner.pendingCurrencies) == 0 && len(owner.pendingPairs) == 0 {
		owner.completeWaiters(owner.pendingWaiters, nil)
		owner.pendingWaiters = nil
		return
	}
	currencies := slices.Sorted(maps.Keys(owner.pendingCurrencies))
	pairs := slices.Sorted(maps.Keys(owner.pendingPairs))
	owner.pendingCurrencies = make(map[string]struct{})
	owner.pendingPairs = make(map[string]struct{})
	ctx, cancel := context.WithCancel(owner.monitor.ctx)
	owner.nextID++
	fetch := &rateFetch{
		id: owner.nextID, targetID: owner.targetID, target: owner.targetCurrency,
		currencies: currencies, pairs: pairs, publish: owner.pendingPublish,
		waiters: owner.pendingWaiters, cancel: cancel,
	}
	owner.pendingPublish = false
	owner.pendingWaiters = nil
	owner.active = fetch
	owner.workers.Add(1)
	go func() {
		defer owner.workers.Done()
		rates, pairRates, failedCurrencies, failedPairs, err := owner.fetchRates(ctx, currencies, pairs, fetch.target)
		select {
		case owner.results <- fetchResult{
			id: fetch.id, targetID: fetch.targetID, rates: rates, pairRates: pairRates,
			failedCurrencies: failedCurrencies, failedPairs: failedPairs, err: err,
		}:
		case <-owner.monitor.ctx.Done():
		}
	}()
}

// fetchRates resolves currencies and pairs independently: a failure in one
// group leaves the other group's results intact.
func (owner *rateOwner) fetchRates(ctx context.Context, currencies, pairs []string, target string) (c.CurrencyRates, c.CurrencyRates, []string, []string, error) {
	resolved := make(c.CurrencyRates, len(currencies))
	toFetch := make([]string, 0, len(currencies))
	for _, currency := range currencies {
		var cached c.CurrencyRate
		if owner.monitor.cache != nil && owner.monitor.cache.Get(currencyRateKey(currency, target), &cached) {
			resolved[currency] = cached
			continue
		}
		toFetch = append(toFetch, currency)
	}
	failedCurrencies, fetchErr := owner.fetchCurrencyBatch(ctx, toFetch, target, func(from string) string { return from }, resolved)
	pairRates, failedPairs, pairErr := owner.fetchPairRates(ctx, pairs)
	return resolved, pairRates, failedCurrencies, failedPairs, errors.Join(fetchErr, pairErr)
}

// fetchCurrencyBatch resolves from -> target rates into resolved (keyed by
// keyFor) and the cache. A rate-limited or 5xx batch fails whole (splitting
// would immediately fire N extra requests into the same limiter); other batch
// errors split per symbol so one broken currency cannot poison its peers.
func (owner *rateOwner) fetchCurrencyBatch(ctx context.Context, currencies []string, target string, keyFor func(from string) string, resolved c.CurrencyRates) ([]string, error) {
	if len(currencies) == 0 {
		return nil, nil
	}
	if owner.monitor.unaryAPI == nil {
		return slices.Clone(currencies), errors.New("Yahoo API is required")
	}
	rates, err := owner.monitor.unaryAPI.GetCurrencyRates(ctx, currencies, target)
	if err == nil {
		owner.storeCurrencyRates(rates, target, keyFor, resolved)
		return nil, nil
	}
	var statusErr *unary.StatusError
	if errors.As(err, &statusErr) && (statusErr.Code == http.StatusTooManyRequests || statusErr.Code >= 500) {
		return slices.Clone(currencies), err
	}
	failed := make([]string, 0, len(currencies))
	for _, currency := range currencies {
		if ctx.Err() != nil {
			failed = append(failed, currency)
			continue
		}
		single, singleErr := owner.monitor.unaryAPI.GetCurrencyRates(ctx, []string{currency}, target)
		if singleErr != nil {
			failed = append(failed, currency)
			continue
		}
		owner.storeCurrencyRates(single, target, keyFor, resolved)
	}
	if len(failed) == 0 {
		return nil, nil
	}
	return failed, err
}

func (owner *rateOwner) storeCurrencyRates(rates c.CurrencyRates, target string, keyFor func(from string) string, resolved c.CurrencyRates) {
	for currency, rate := range rates {
		resolved[keyFor(currency)] = rate
		if owner.monitor.cache != nil {
			owner.monitor.cache.Set(currencyRateKey(currency, target), rate, owner.monitor.rateTTL)
		}
	}
}

// fetchPairRates resolves cross pairs per quote-currency group; a failing
// group only fails its own pairs.
func (owner *rateOwner) fetchPairRates(ctx context.Context, pairs []string) (c.CurrencyRates, []string, error) {
	resolved := make(c.CurrencyRates, len(pairs))
	byTarget := make(map[string][]string)
	for _, pair := range pairs {
		from, to, ok := c.ParseCurrencyPair(pair)
		if !ok {
			continue
		}
		var cached c.CurrencyRate
		if owner.monitor.cache != nil && owner.monitor.cache.Get(currencyRateKey(from, to), &cached) {
			resolved[from+to] = cached
			continue
		}
		byTarget[to] = append(byTarget[to], from)
	}
	var failedPairs []string
	var fetchErr error
	for _, target := range slices.Sorted(maps.Keys(byTarget)) {
		failed, err := owner.fetchCurrencyBatch(ctx, byTarget[target], target, func(from string) string { return from + target }, resolved)
		for _, currency := range failed {
			failedPairs = append(failedPairs, currency+target)
		}
		fetchErr = errors.Join(fetchErr, err)
	}
	return resolved, failedPairs, fetchErr
}

func (owner *rateOwner) finish(result fetchResult) {
	fetch := owner.active
	if fetch == nil || fetch.id != result.id {
		return
	}
	owner.active = nil
	fetch.cancel()
	if result.targetID == owner.targetID && fetch.targetID == owner.targetID {
		now := time.Now()
		if len(result.rates) > 0 {
			owner.currencyRateCache.store(result.rates, now)
			for currency := range result.rates {
				owner.requestedCurrencies[currency] = struct{}{}
				// A symbol that fetched successfully needs no pending retry.
				delete(owner.retryCurrencies, currency)
			}
		}
		if len(result.pairRates) > 0 {
			owner.pairRateCache.store(result.pairRates, now)
			for pair := range result.pairRates {
				delete(owner.retryPairs, pair)
			}
		}
		if result.err != nil {
			for _, currency := range result.failedCurrencies {
				owner.deferRetry(owner.retryCurrencies, currency, now)
			}
			for _, pair := range result.failedPairs {
				owner.deferRetry(owner.retryPairs, pair, now)
			}
			if owner.monitor.chanError != nil {
				owner.pendingErrors = append(owner.pendingErrors, result.err)
			}
			owner.completeWaiters(fetch.waiters, result.err)
		} else {
			owner.completeWaiters(fetch.waiters, nil)
		}
		if fetch.publish && (result.err == nil || len(result.rates) > 0 || len(result.pairRates) > 0) {
			rates := owner.currencyRateCache.snapshot(now)
			maps.Copy(rates, owner.pairRateCache.snapshot(now))
			if len(rates) > 0 {
				owner.pendingUpdate = rates
			}
		}
		owner.scheduleRetry()
		owner.scheduleRefresh(now)
	}
	owner.startNext()
}

func (owner *rateOwner) reply(reply chan error, err error) {
	select {
	case reply <- err:
	default:
	}
}

func (owner *rateOwner) completeWaiters(waiters []chan error, err error) {
	for _, waiter := range waiters {
		owner.reply(waiter, err)
	}
}

func (owner *rateOwner) shutdown(err error) {
	if owner.retryTimer != nil {
		owner.retryTimer.Stop()
	}
	if owner.refreshTimer != nil {
		owner.refreshTimer.Stop()
	}
	if owner.active != nil {
		owner.active.cancel()
		owner.completeWaiters(owner.active.waiters, err)
	}
	owner.completeWaiters(owner.pendingWaiters, err)
	owner.pendingWaiters = nil
	owner.monitor.cancel()
	owner.workers.Wait()
}
