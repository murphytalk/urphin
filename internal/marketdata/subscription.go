package mktdata

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/marketdata/mktfeed"
)

// mergeCoalescedQuoteUpdates merges two parked mailbox updates for the same
// symbol by arrival order (coalescing never compares revisions across
// sources): the later arrival keeps its identity and price-bearing fields,
// metadata omitted by it is preserved from the earlier one, and the highest
// revision survives so the downstream stale gate stays enabled.
func mergeCoalescedQuoteUpdates(existing, incoming c.QuoteUpdate) c.QuoteUpdate {
	if incoming.QuotePrice == nil {
		incoming.QuotePrice = existing.QuotePrice
	}
	if incoming.Name == "" {
		incoming.Name = existing.Name
	}
	if existing.Revision > incoming.Revision {
		incoming.Revision = existing.Revision
	}
	incoming.Fundamental = mergeFundamental(incoming.Fundamental, existing.Fundamental)
	if incoming.QuoteExtended.MarketCap == 0 {
		incoming.QuoteExtended.MarketCap = existing.QuoteExtended.MarketCap
	}
	if incoming.QuoteExtended.Volume == 0 {
		incoming.QuoteExtended.Volume = existing.QuoteExtended.Volume
	}
	return incoming
}

const subscriptionChannelSize = 64

type Subscription struct {
	service *Service
	symbols map[string]struct{}
	visible []string
	updates chan c.QuoteUpdate
	// outbound coalesces per symbol; its pump is the only sender on updates,
	// so concurrent readers can never observe an older tick after a newer
	// one (C3).
	outbound *mktfeed.CoalescingQueue[string, c.QuoteUpdate]
	closed   bool // guarded by service.mu
}

func (s *Subscription) Updates() <-chan c.QuoteUpdate { return s.updates }

// SetVisibleSymbols changes ordered display priorities; all subscribed symbols remain desired.
func (s *Subscription) SetVisibleSymbols(symbols []string) error {
	s.service.mu.Lock()
	defer s.service.mu.Unlock()
	if s.closed {
		return errors.New("market data subscription is closed")
	}
	for _, symbol := range symbols {
		if _, exists := s.symbols[symbol]; !exists {
			return fmt.Errorf("visible symbol %q is not subscribed", symbol)
		}
	}
	if slices.Equal(s.visible, symbols) {
		return nil
	}
	s.visible = slices.Clone(symbols)
	s.service.reconcileSymbols()
	return nil
}

func (m *Service) visibleUnion() []string {
	seen := make(map[string]bool)
	var symbols []string
	for sub := range m.subscribers {
		for _, symbol := range sub.visible {
			if !seen[symbol] {
				seen[symbol] = true
				symbols = append(symbols, symbol)
			}
		}
	}
	return symbols
}

func (s *Subscription) Close() {
	s.service.mu.Lock()
	defer s.service.mu.Unlock()
	if s.closed {
		return
	}
	s.removeLocked()

	s.service.reconcileSymbols()
}

// Replace changes demand atomically with respect to market-data routing.
func (s *Subscription) Replace(ctx context.Context, symbols, visible []string) (*Subscription, error) {
	service := s.service
	service.mu.Lock()
	sub, fx, err := service.subscribeLocked(symbols, visible, s)
	request := service.fxRequestFor(fx)
	service.mu.Unlock()
	service.sendFxPairRates(request)
	return sub, err
}

// closeLocked stops outbound delivery — the queue flushes everything still
// parked into the channel buffer, so a quote acknowledged by deliverQuote
// stays readable unless it exceeds the remaining buffer — then closes the
// update channel so readers observe the remaining buffer and then !ok.
func (s *Subscription) closeLocked() {
	if s.closed {
		return
	}
	s.closed = true
	s.outbound.Close()
	close(s.updates)
}

func (s *Subscription) removeLocked() {
	delete(s.service.subscribers, s)
	slog.Debug("Market-data subscription closed", "symbol_count", len(s.symbols), "subscriber_count", len(s.service.subscribers))
	s.closeLocked()
	union := s.service.routingUnion()
	for symbol := range s.symbols {
		if _, remains := union[symbol]; !remains {
			delete(s.service.coveredSymbols, symbol)
		}
	}
	select {
	case s.service.prune <- struct{}{}:
	default:
	}
}

func (m *Service) Subscribe(symbols []string) (*Subscription, error) {
	return m.SubscribeWithVisibility(symbols, nil)
}

func (m *Service) SubscribeWithVisibility(symbols, visible []string) (*Subscription, error) {
	m.mu.Lock()
	sub, fx, err := m.subscribeLocked(symbols, visible, nil)
	request := m.fxRequestFor(fx)
	m.mu.Unlock()
	m.sendFxPairRates(request)
	return sub, err
}

// fxRequest is the FX work computed while Service.mu is held; the queue send
// runs after the lock is released so a full queue cannot stall quote delivery.
type fxRequest struct {
	ctx    context.Context
	pairs  []string
	target string
}

// fxRequestFor runs with service.mu held: coveredSymbols and targetCurrency
// belong to the run loop, so reading them outside the lock races.
func (m *Service) fxRequestFor(pairs []string) fxRequest {
	return fxRequest{ctx: m.ctx, pairs: m.uncoveredSymbols(pairs), target: m.targetCurrency}
}

// sendFxPairRates queues an FX request outside Service.mu: the bounded send
// must never stall quote delivery while the lock is held (Step 1 item 14).
func (m *Service) sendFxPairRates(request fxRequest) {
	if len(request.pairs) == 0 {
		return
	}
	if err := requestFxPairRates(request.ctx, request.pairs, request.target, m.fxRequests, m.fxPairRequests); err != nil {
		slog.Warn("Queue FX rates", "error", err)
	}
}

func (m *Service) subscribeLocked(symbols, visible []string, old *Subscription) (*Subscription, []string, error) {
	if m.state == lifecycleStopping || m.state == lifecycleStopped {
		return nil, nil, errors.New("market data service is stopped")
	}
	members := make(map[string]struct{}, len(symbols))
	var fx []string
	for _, symbol := range symbols {
		if symbol == "" {
			return nil, nil, errors.New("empty symbol")
		}
		members[symbol] = struct{}{}
		if _, ok := m.fxPairSet[symbol]; ok {
			fx = append(fx, symbol)
		}
	}
	for _, symbol := range visible {
		if _, exists := members[symbol]; !exists {
			return nil, nil, fmt.Errorf("visible symbol %q is not subscribed", symbol)
		}
	}
	sub := &Subscription{service: m, symbols: members, visible: slices.Clone(visible), updates: make(chan c.QuoteUpdate, max(subscriptionChannelSize, len(members))),
		outbound: mktfeed.NewCoalescingQueue[string, c.QuoteUpdate](nil, mergeCoalescedQuoteUpdates)}
	sub.outbound.SetOutput(sub.updates)
	m.subscribers[sub] = struct{}{}
	if old != nil {
		old.removeLocked()
	}
	slog.Debug("Market-data subscription created", "symbol_count", len(members), "subscriber_count", len(m.subscribers))
	for symbol := range members {
		if quote, ok := m.fxQuotes[symbol]; ok {
			deliverQuote(sub, c.NewQuoteUpdate(quote, 0, 0), members)
		}
		if quote, ok := m.coveredSymbols[symbol]; ok {
			deliverQuote(sub, quote, members)
		}
	}
	if len(fx) == 0 || m.state != lifecycleRunning {
		fx = nil
	}
	m.reconcileSymbolsFor(sub)
	return sub, fx, nil
}

func (m *Service) reconcileSymbols() { m.reconcileSymbolsFor(nil) }

// reconcileSymbolsFor runs with service.mu held.
func (m *Service) reconcileSymbolsFor(sub *Subscription) {
	if m.state != lifecycleStarting && m.state != lifecycleRunning {
		return
	}
	m.reconcileProviders(m.sources(), sub, false)
}

// reconcileProviders runs with service.mu held. Starting a provider seeds all
// subscribers. Later subscription changes seed only the new subscription.
func (m *Service) reconcileProviders(sources []c.QuoteSource, sub *Subscription, start bool) {
	m.reconcileCalls++
	symbols, visible := cloneSymbols(m.symbolUnion()), m.visibleUnion()
	m.router.ensureCapacity(len(symbols))
	for _, source := range sources {
		provider := m.feeds[source]
		desired := m.providerSymbols(source, symbols)
		var priority, periodic []string
		if _, ok := provider.feed.(mktfeed.VisibilityFeed); ok {
			priority = m.providerSymbols(source, visible)
		}
		if _, ok := provider.feed.(mktfeed.PeriodicFeed); ok && source == c.QuoteSourceYahoo {
			periodic = m.uncoveredSymbols(desired)
		}
		var seeds []seedTarget
		if start || sub != nil {
			seeds = m.captureSeedTargets(source, sub)
		}
		if start && m.state == lifecycleStarting {
			m.startingFeeds[source] = true
		}
		provider.setDemand(desired, priority, periodic, seeds, start)
	}
}

func (o *Service) uncoveredSymbols(symbols []string) []string {
	uncovered := make([]string, 0, len(symbols))
	for _, symbol := range symbols {
		if _, covered := o.coveredSymbols[symbol]; !covered {
			uncovered = append(uncovered, symbol)
		}
	}
	return uncovered
}

func (o *Service) snapshot() *ownerSnapshot {
	snapshot := &ownerSnapshot{
		state: o.state, subscribers: make(map[*Subscription]struct{}, len(o.subscribers)),
		feeds:   make(map[c.QuoteSource]mktfeed.MktDataFeed, len(o.feeds)),
		pending: make(map[c.QuoteSource]bool), union: o.symbolUnion(),
	}
	for sub := range o.subscribers {
		snapshot.subscribers[sub] = struct{}{}
	}
	for source, provider := range o.feeds {
		snapshot.feeds[source] = provider.feed
		if provider.status().Pending {
			snapshot.pending[source] = true
		}
	}
	return snapshot
}

func (o *Service) symbolUnion() map[string]struct{} {
	symbols := o.routingUnion()
	maps.Copy(symbols, o.indexSet)
	return symbols
}
