package mktdata

import (
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/marketdata/mktfeed"
)

// ProviderStatus is a point-in-time view of a feed's reconciliation state.
type ProviderStatus struct {
	DesiredSymbols []string
	AppliedSymbols []string
	Generation     int
	Pending        bool
	LastError      error
}

type providerEvent struct {
	source     c.QuoteSource
	generation int
	symbols    []string
	setSymbols bool
	started    bool
	startup    bool
	quotes     []c.QuoteUpdate
	seeds      []seedTarget
	streamed   []string
	stage      string
	err        error
}

type providerRuntime struct {
	feed            mktfeed.MktDataFeed
	mu              sync.Mutex
	kick            chan struct{}
	desired         []string
	desiredPeriodic []string
	appliedPeriodic []string
	visible         []string
	appliedVisible  []string
	applied         []string
	seeds           []seedTarget
	needsSnapshot   bool
	startNeeded     bool
	started         bool
	generation      int
	nextGen         int
	lastErr         error
	backoff         time.Duration
}

func (p *providerRuntime) signal() {
	select {
	case p.kick <- struct{}{}:
	default:
	}
}

// setDemand publishes one complete change before waking the worker. A nil
// periodic set disables the capability; an empty set pauses periodic polling.
func (p *providerRuntime) setDemand(symbols, visible, periodic []string, seeds []seedTarget, start bool) {
	p.mu.Lock()
	snapshot := start || len(seeds) > 0 || !slices.Equal(p.desired, symbols)
	changed := snapshot || !slices.Equal(p.visible, visible) || periodicChanged(periodic, p.desiredPeriodic)
	p.desired, p.visible, p.desiredPeriodic = symbols, visible, periodic
	p.needsSnapshot = p.needsSnapshot || snapshot
	p.startNeeded = p.startNeeded || start
	p.seeds = append(p.seeds, seeds...)
	p.mu.Unlock()
	if changed {
		p.signal()
	}
}

func periodicChanged(desired, applied []string) bool {
	return desired != nil && (applied == nil || !slices.Equal(desired, applied))
}

func (p *providerRuntime) status() ProviderStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	return ProviderStatus{
		DesiredSymbols: slices.Clone(p.desired), AppliedSymbols: slices.Clone(p.applied),
		Generation: p.generation,
		Pending:    p.startNeeded && !p.started || p.needsSnapshot || !slices.Equal(p.desired, p.applied) || periodicChanged(p.desiredPeriodic, p.appliedPeriodic) || p.lastErr != nil || !slices.Equal(p.visible, p.appliedVisible),
		LastError:  p.lastErr,
	}
}

func (o *Service) runProvider(source c.QuoteSource, p *providerRuntime) {
	defer o.workers.Done()
	ctx := o.workerCtx
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.kick:
		}
		for {
			if ctx.Err() != nil {
				return
			}
			p.mu.Lock()
			symbols := slices.Clone(p.desired)
			periodic := slices.Clone(p.desiredPeriodic)
			visible := slices.Clone(p.visible)
			setVisible := !slices.Equal(visible, p.appliedVisible)
			appliedCount := len(p.applied)
			setSymbols := !slices.Equal(symbols, p.applied)
			setPeriodic := periodicChanged(periodic, p.appliedPeriodic)
			start := p.startNeeded && !p.started
			snapshot := p.needsSnapshot || setSymbols || start
			seeds := slices.Clone(p.seeds)
			generation := p.generation
			if setSymbols {
				p.nextGen++
				generation = p.nextGen
			}
			p.mu.Unlock()
			if !setSymbols && !setPeriodic && !setVisible && !start && !snapshot {
				break
			}
			event := providerEvent{source: source, generation: generation, symbols: symbols, seeds: seeds, startup: start}
			visibleApplied := false
			if setVisible {
				if err := p.feed.(mktfeed.VisibilityFeed).SetVisibleSymbols(ctx, visible); err != nil {
					event.stage, event.err = "set visibility", err
				} else {
					visibleApplied = true
				}
			}
			if event.err == nil && setSymbols {
				slog.Debug("Reconciling market-data subscriptions", "source", source, "generation", generation, "desired_count", len(symbols), "applied_count", appliedCount, "symbols", symbols)
				if err := p.feed.SetSymbols(ctx, symbols, generation); err != nil {
					event.stage, event.err = "set subscriptions", err
				}
				if event.err == nil {
					event.setSymbols = true
				}
			}
			periodicApplied := false
			if event.err == nil && setPeriodic {
				if err := p.feed.(mktfeed.PeriodicFeed).SetPeriodicSymbols(ctx, periodic); err != nil {
					event.stage, event.err = "set periodic subscriptions", err
				} else {
					periodicApplied = true
				}
			}
			if event.err == nil && start {
				if err := p.feed.Start(ctx); err != nil {
					event.stage, event.err = "start", err
				} else {
					event.started = true
				}
			}
			if event.err == nil && snapshot {
				var err error
				event.quotes, err = p.feed.Snapshot(ctx, false)
				if err != nil {
					event.stage, event.err = "read snapshot", err
				}
			}
			p.mu.Lock()
			if periodicApplied {
				p.appliedPeriodic = slices.Clone(periodic)
			}
			if visibleApplied {
				p.appliedVisible = slices.Clone(visible)
			}
			if event.setSymbols {
				p.applied, p.generation = slices.Clone(symbols), generation
			}
			if event.started {
				p.started = true
			}
			if event.err == nil {
				p.lastErr, p.backoff = nil, 0
				if len(p.seeds) >= len(seeds) {
					p.seeds = p.seeds[len(seeds):]
				}
				p.needsSnapshot = len(p.seeds) > 0 || !slices.Equal(p.desired, symbols)
			} else {
				p.lastErr = fmt.Errorf("%s %s: %w", source, event.stage, event.err)
				if p.backoff == 0 {
					p.backoff = 100 * time.Millisecond
				} else {
					p.backoff = min(p.backoff*2, 5*time.Second)
				}
			}
			backoff := p.backoff
			p.mu.Unlock()
			if ss, ok := p.feed.(mktfeed.StreamSymbols); ok {
				event.streamed = ss.StreamingSymbols()
			}
			select {
			case o.results <- event:
			case <-ctx.Done():
				return
			}
			slog.Debug("Market-data reconciliation completed", "source", source, "generation", generation, "startup", start, "desired_count", len(symbols), "quote_count", len(event.quotes), "seed_targets", len(seeds), "stage", event.stage, "error", event.err)
			if event.err != nil {
				timer := time.NewTimer(backoff)
				select {
				case <-timer.C:
				case <-p.kick:
				case <-ctx.Done():
					timer.Stop()
					return
				}
				continue
			}
		}
	}
}

func (o *Service) providerSupports(source c.QuoteSource, symbol string) bool {
	if source == c.QuoteSourceYahoo {
		return true
	}
	provider := o.feeds[source]
	if provider == nil {
		return false
	}
	capability, ok := provider.feed.(mktfeed.Capability)
	if _, fxPair := o.fxPairSet[symbol]; fxPair {
		return ok && capability.SupportFx()
	}
	if _, index := o.indexSet[symbol]; index {
		return ok && capability.SupportIndex()
	}
	if !ok {
		return true
	}
	switch mktfeed.ClassifySymbol(symbol) {
	case mktfeed.SymbolFx, mktfeed.SymbolIndex, mktfeed.SymbolCrypto, mktfeed.SymbolFuture:
		// Unconfigured FX pairs, watchlist indexes, crypto and futures
		// stay Yahoo-only (P2); foreign listings still route by currency.
		return false
	}
	return capability.SupportsCurrency(mktfeed.TickerCurrency(symbol))
}

func (o *Service) providerSymbols(source c.QuoteSource, symbols []string) []string {
	filtered := make([]string, 0, len(symbols))
	for _, symbol := range symbols {
		if source == c.QuoteSourceYahoo {
			if _, fxPair := o.fxPairSet[symbol]; fxPair {
				continue
			}
			if _, index := o.indexSet[symbol]; index {
				if _, covered := o.coveredSymbols[symbol]; covered {
					continue
				}
			}
		}
		if o.providerSupports(source, symbol) {
			filtered = append(filtered, symbol)
		}
	}
	return filtered
}

func (o *Service) handleProviderEvent(event providerEvent) {
	provider := o.feeds[event.source]
	if provider == nil {
		return
	}
	if event.setSymbols {
		for _, update := range o.router.setGeneration(event.source, event.generation) {
			o.handleQuote(event.source, update)
		}
	}
	if event.streamed != nil {
		o.applyStreamedSymbols(event.source, event.streamed)
	}
	if event.err != nil {
		if event.startup && o.state == lifecycleStarting && o.startingFeeds[event.source] {
			o.startErrors = append(o.startErrors, fmt.Errorf("%s %s market-data feed: %w", event.stage, event.source, event.err))
		} else {
			slog.Error("Market-data provider reconciliation failed", "source", event.source, "stage", event.stage, "error", event.err)
		}
	} else if len(event.seeds) > 0 {
		for _, quote := range event.quotes {
			o.handleQuoteTo(event.source, quote, event.seeds)
		}
	}
	o.flushCoverageChange()
	if event.startup && o.state == lifecycleStarting && o.startingFeeds[event.source] {
		delete(o.startingFeeds, event.source)
		o.completeStart()
	}
}

func (o *Service) sources() []c.QuoteSource {
	sources := make([]c.QuoteSource, 0, len(o.feeds))
	for source := range o.feeds {
		sources = append(sources, source)
	}
	slices.Sort(sources)
	return sources
}
