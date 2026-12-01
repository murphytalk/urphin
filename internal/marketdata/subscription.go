package mktdata

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/marketdata/mktfeed"
)

const subscriptionChannelSize = 64

type Subscription struct {
	service *Service
	symbols map[string]struct{}
	visible []string
	updates chan c.QuoteUpdate
	closed  bool // guarded by service.mu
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
	defer service.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.closed {
		return nil, errors.New("market data subscription is closed")
	}
	return service.subscribeLocked(symbols, visible, s)
}

func (s *Subscription) removeLocked() {
	s.closed = true
	delete(s.service.subscribers, s)
	slog.Debug("Market-data subscription closed", "symbol_count", len(s.symbols), "subscriber_count", len(s.service.subscribers))
	close(s.updates)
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
	defer m.mu.Unlock()
	return m.subscribeLocked(symbols, visible, nil)
}

func (m *Service) subscribeLocked(symbols, visible []string, old *Subscription) (*Subscription, error) {
	if m.state == lifecycleStopping || m.state == lifecycleStopped {
		return nil, errors.New("market data service is stopped")
	}
	members := make(map[string]struct{}, len(symbols))
	var fx []string
	for _, symbol := range symbols {
		if symbol == "" {
			return nil, errors.New("empty symbol")
		}
		members[symbol] = struct{}{}
		if _, ok := m.fxPairSet[symbol]; ok {
			fx = append(fx, symbol)
		}
	}
	for _, symbol := range visible {
		if _, exists := members[symbol]; !exists {
			return nil, fmt.Errorf("visible symbol %q is not subscribed", symbol)
		}
	}
	sub := &Subscription{service: m, symbols: members, visible: slices.Clone(visible), updates: make(chan c.QuoteUpdate, max(subscriptionChannelSize, len(members)))}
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
	if len(fx) > 0 && m.state == lifecycleRunning {
		if err := requestFxPairRates(m.ctx, m.uncoveredFXPairs(fx), m.targetCurrency, m.fxRequests, m.fxPairRequests); err != nil {
			slog.Warn("Queue subscribed FX rates", "error", err)
		}
	}
	m.reconcileSymbolsFor(sub)
	return sub, nil
}

func (m *Service) reconcileSymbols() { m.reconcileSymbolsFor(nil) }

// reconcileSymbolsFor runs with service.mu held.
func (m *Service) reconcileSymbolsFor(sub *Subscription) {
	if m.state != lifecycleStarting && m.state != lifecycleRunning {
		return
	}
	union := cloneSymbols(m.symbolUnion())
	for _, source := range m.sources() {
		var seeds []seedTarget
		if sub != nil {
			seeds = m.captureSeedTargets(source, sub, sub.symbols)
		}
		m.feeds[source].setVisible(m.providerSymbols(source, m.visibleUnion()))
		desired := m.providerSymbols(source, union)
		m.feeds[source].setDesired(desired, seeds)
		if source == c.QuoteSourceYahoo {
			if _, ok := m.feeds[source].feed.(interface {
				SetPeriodicSymbols(context.Context, []string) error
			}); !ok {
				continue
			}
			periodic := make([]string, 0, len(desired))
			for _, symbol := range desired {
				if _, covered := m.coveredSymbols[symbol]; !covered {
					periodic = append(periodic, symbol)
				}
			}
			m.feeds[source].setDesiredPeriodic(periodic)
		}
	}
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
	symbols := make(map[string]struct{}, len(o.indexSet))
	for symbol := range o.indexSet {
		symbols[symbol] = struct{}{}
	}
	for sub := range o.subscribers {
		for symbol := range sub.symbols {
			symbols[symbol] = struct{}{}
		}
	}
	return symbols
}
