package mktdata

import (
	"log/slog"
	"maps"
	"slices"
	"sync/atomic"

	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/marketdata/mktfeed"
)

type quoteVersion struct {
	generation int
	revision   int64
	sequence   uint64
}

// router state is touched by Service.run, apart from the test ingress hook.
type router struct {
	versions     map[c.QuoteSource]map[string]quoteVersion
	fundamentals map[string]c.AssetQuote
	generations  map[c.QuoteSource]int
	// pending parks future-generation updates per symbol so a burst overwrites
	// stale ticks for the same symbol instead of crowding out other symbols
	// (E2). Capacity bounds distinct parked symbols; ensureCapacity keeps it at
	// or above the subscribed union so a demanded symbol is never dropped.
	pending  map[c.QuoteSource]map[int]map[string]c.QuoteUpdate
	capacity int
	sequence uint64
	latest   atomic.Uint64
}

func newRouter(capacity int) router {
	if capacity <= 0 {
		capacity = quoteChanSize
	}
	return router{
		versions: make(map[c.QuoteSource]map[string]quoteVersion), fundamentals: make(map[string]c.AssetQuote),
		generations: make(map[c.QuoteSource]int), pending: make(map[c.QuoteSource]map[int]map[string]c.QuoteUpdate),
		capacity: capacity,
	}
}

// ensureCapacity grows pending so a generation change can park every demanded
// symbol; the subscribed union can outgrow the configured queue size after
// construction. Runs under Service.mu like every other router access.
func (r *router) ensureCapacity(symbols int) {
	if symbols > r.capacity {
		r.capacity = symbols
	}
}

func (r *router) setGeneration(source c.QuoteSource, generation int) []c.QuoteUpdate {
	r.generations[source] = generation
	var ready []c.QuoteUpdate
	for candidate, updates := range r.pending[source] {
		if candidate == generation {
			// Deterministic replay order.
			for _, symbol := range slices.Sorted(maps.Keys(updates)) {
				ready = append(ready, updates[symbol])
			}
		}
		if candidate <= generation {
			delete(r.pending[source], candidate)
		}
	}
	return ready
}

func (r *router) accept(source c.QuoteSource, update c.QuoteUpdate, symbol string, nextGen int) (c.QuoteUpdate, bool) {
	if update.Generation != 0 && update.Generation != r.generations[source] {
		generation := r.generations[source]
		if update.Generation > generation && update.Generation <= nextGen {
			if r.pending[source] == nil {
				r.pending[source] = make(map[int]map[string]c.QuoteUpdate)
			}
			if r.pending[source][update.Generation] == nil {
				r.pending[source][update.Generation] = make(map[string]c.QuoteUpdate)
			}
			pending := r.pending[source][update.Generation]
			if existing, coalesce := pending[symbol]; coalesce {
				pending[symbol] = mergePendingUpdates(existing, update.Clone())
			} else if len(pending) < r.capacity {
				pending[symbol] = update.Clone()
			} else {
				slog.Debug("Pending quote dropped for unseen symbol at capacity", "source", source, "symbol", symbol, "capacity", r.capacity)
			}
		}
		return c.QuoteUpdate{}, false
	}
	if symbol == "" {
		return c.QuoteUpdate{}, false
	}
	update.Symbol = symbol
	current := r.versions[source][symbol]
	if current.generation == update.Generation && update.Revision > 0 && current.revision > update.Revision {
		return c.QuoteUpdate{}, false
	}
	prevAsset, hadPrev := r.fundamentals[symbol]
	incomingName := update.Name
	incomingFund := update.Fundamental
	if hadPrev {
		if prevAsset.Name != "" && (source != c.QuoteSourceYahoo || update.Name == "") {
			update.Name = prevAsset.Name
		}
		if source != c.QuoteSourceYahoo {
			update.Fundamental = mergeFundamental(update.Fundamental, prevAsset.Fundamental)
		}
		if update.QuoteExtended.MarketCap == 0 {
			update.QuoteExtended.MarketCap = prevAsset.QuoteExtended.MarketCap
		}
		if update.QuoteExtended.Volume == 0 {
			update.QuoteExtended.Volume = prevAsset.QuoteExtended.Volume
		}
	}
	if source == c.QuoteSourceYahoo {
		var prevFund Fundamental
		if hadPrev {
			prevFund = fundamentalFromAssetQuote(symbol, prevAsset)
		}
		nextFund, classificationChanged := mergeYahooFundamental(prevFund, symbol, incomingName, incomingFund)
		var storedFund *c.Fundamental
		if (hadPrev && prevAsset.Fundamental != nil) || incomingFund != nil {
			storedFund = &nextFund
			delivered := nextFund
			update.Fundamental = &delivered
		} else {
			update.Fundamental = nil
		}
		r.fundamentals[symbol] = c.AssetQuote{
			Name:          update.Name,
			Fundamental:   storedFund,
			QuoteExtended: update.QuoteExtended,
		}
		if classificationChanged {
			slog.Info("Yahoo ticker fundamentals", "symbol", symbol, "sector", nextFund.Sector, "industry", nextFund.Industry)
		}
	}
	if r.versions[source] == nil {
		r.versions[source] = make(map[string]quoteVersion)
	}
	r.sequence++
	r.latest.Store(r.sequence)
	r.versions[source][symbol] = quoteVersion{generation: update.Generation, revision: update.Revision, sequence: r.sequence}
	return update, true
}

// mergePendingUpdates merges two parked future-generation updates for the same
// symbol. The update with the highest revision owns the price-bearing fields
// (QuotePrice, QuoteExtended), so a stale burst tick cannot replace a newer
// pending price while hiding behind its inflated revision; metadata omitted by
// that update is preserved from the other one.
func mergePendingUpdates(existing, incoming c.QuoteUpdate) c.QuoteUpdate {
	price, other := incoming, existing
	if existing.Revision > incoming.Revision {
		price, other = existing, incoming
	}
	merged := price
	if merged.QuotePrice == nil {
		merged.QuotePrice = other.QuotePrice
	}
	if merged.Name == "" {
		merged.Name = other.Name
	}
	merged.Fundamental = mergeFundamental(merged.Fundamental, other.Fundamental)
	if merged.QuoteExtended.MarketCap == 0 {
		merged.QuoteExtended.MarketCap = other.QuoteExtended.MarketCap
	}
	if merged.QuoteExtended.Volume == 0 {
		merged.QuoteExtended.Volume = other.QuoteExtended.Volume
	}
	return merged
}

func (r *router) prune(union map[string]struct{}) {
	for source, versions := range r.versions {
		for symbol := range versions {
			if _, ok := union[symbol]; !ok {
				delete(versions, symbol)
			}
		}
		if len(versions) == 0 {
			delete(r.versions, source)
		}
	}
	for symbol := range r.fundamentals {
		if _, ok := union[symbol]; !ok {
			delete(r.fundamentals, symbol)
		}
	}
}

func (o *Service) captureSeedTargets(source c.QuoteSource, selected *Subscription) []seedTarget {
	baseline := o.router.latest.Load()
	var targets []seedTarget
	for sub := range o.subscribers {
		if selected != nil && sub != selected {
			continue
		}
		members := make(map[string]struct{})
		for symbol := range sub.symbols {
			if o.providerSupports(source, symbol) {
				members[symbol] = struct{}{}
			}
		}
		if len(members) != 0 {
			targets = append(targets, seedTarget{sub: sub, symbols: members, sequence: baseline})
		}
	}
	return targets
}

func (o *Service) handleQuote(source c.QuoteSource, update c.QuoteUpdate) {
	o.handleQuoteTo(source, update, nil)
}

func (o *Service) handleQuoteTo(source c.QuoteSource, update c.QuoteUpdate, targets []seedTarget) {
	if o.state != lifecycleStarting && o.state != lifecycleRunning {
		return
	}
	provider := o.feeds[source]
	if provider == nil {
		return
	}
	symbol := quoteSymbol(update)
	if symbol == "" || !o.providerSupports(source, symbol) {
		return
	}
	if targets != nil {
		current := o.router.versions[source][symbol]
		valid := make([]seedTarget, 0, len(targets))
		for _, target := range targets {
			_, active := o.subscribers[target.sub]
			if _, ok := target.symbols[symbol]; ok && active && current.sequence <= target.sequence {
				valid = append(valid, target)
			}
		}
		if len(valid) == 0 {
			slog.Debug("Market-data seed skipped", "source", source, "symbol", symbol, "seed_targets", len(targets), "current_sequence", current.sequence)
			return
		}
		targets = valid
	}
	nextGen := 0
	if update.Generation != 0 && update.Generation != o.router.generations[source] {
		provider.mu.Lock()
		nextGen = provider.nextGen
		provider.mu.Unlock()
	}
	accepted, ok := o.router.accept(source, update, symbol, nextGen)
	if !ok {
		return
	}
	if source == c.QuoteSourceYahoo {
		if live, covered := o.coveredSymbols[symbol]; covered {
			enriched := mergeYahooMetadata(live, accepted)
			if enriched.Name == live.Name && sameFundamental(enriched.Fundamental, live.Fundamental) && enriched.QuoteExtended == live.QuoteExtended {
				return
			}
			o.coveredSymbols[symbol] = enriched.Clone()
			accepted = enriched
		}
	} else if targets == nil && accepted.QuotePrice != nil && accepted.QuotePrice.Usable(accepted.Class) {
		// Cached Snapshot seeds (targets != nil) must never establish live
		// coverage; only live ticks for actively streamed symbols disable
		// Yahoo fallback (C1).
		if o.isSymbolStreamed(source, symbol) {
			if _, demanded := o.routingUnion()[symbol]; demanded {
				if _, covered := o.coveredSymbols[symbol]; !covered {
					o.coveredSymbols[symbol] = accepted.Clone()
					slog.Info("Yahoo quote fallback disabled after live price", "symbol", symbol, "source", source)
					o.coverageChanged = true
				} else {
					o.coveredSymbols[symbol] = accepted.Clone()
				}
			}
		}
	}
	if accepted.Class == c.AssetClassFx {
		_, covered := o.coveredSymbols[symbol]
		if source != c.QuoteSourceYahoo || !covered {
			if quote, ok := accepted.ToAssetQuote(nil); ok {
				o.fxQuotes[symbol] = quote
			}
		}
	}
	if qp := accepted.QuotePrice; qp != nil && qp.Usable(accepted.Class) {
		o.priceMu.Lock()
		o.prices[symbol] = qp.Price
		o.priceMu.Unlock()
	}
	if targets != nil {
		for _, target := range targets {
			deliverQuote(target.sub, accepted, target.symbols)
		}
		return
	}
	for sub := range o.subscribers {
		deliverQuote(sub, accepted, sub.symbols)
	}
}

func mergeYahooMetadata(live, yahoo c.QuoteUpdate) c.QuoteUpdate {
	if live.Name == "" {
		live.Name = yahoo.Name
	}
	live.Fundamental = mergeFundamental(live.Fundamental, yahoo.Fundamental)
	if live.QuoteExtended.MarketCap == 0 {
		live.QuoteExtended.MarketCap = yahoo.QuoteExtended.MarketCap
	}
	if live.QuoteExtended.Volume == 0 {
		live.QuoteExtended.Volume = yahoo.QuoteExtended.Volume
	}
	return live
}

func mergeFundamental(live, yahoo *c.Fundamental) *c.Fundamental {
	if yahoo == nil {
		if live == nil {
			return nil
		}
		copy := *live
		return &copy
	}
	var merged c.Fundamental
	if live != nil {
		merged = *live
	}
	if merged.Ticker == "" {
		merged.Ticker = yahoo.Ticker
	}
	if merged.Name == "" {
		merged.Name = yahoo.Name
	}
	if merged.Sector == "" {
		merged.Sector = yahoo.Sector
	}
	if merged.Industry == "" {
		merged.Industry = yahoo.Industry
	}
	if merged.FiftyTwoWeekHigh == 0 {
		merged.FiftyTwoWeekHigh = yahoo.FiftyTwoWeekHigh
	}
	if merged.FiftyTwoWeekLow == 0 {
		merged.FiftyTwoWeekLow = yahoo.FiftyTwoWeekLow
	}
	return &merged
}

func sameFundamental(left, right *c.Fundamental) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func (o *Service) LatestPrice(symbol string) (float64, bool) {
	o.priceMu.RLock()
	defer o.priceMu.RUnlock()
	price, ok := o.prices[symbol]
	return price, ok
}

func (o *Service) isSymbolStreamed(source c.QuoteSource, symbol string) bool {
	provider := o.feeds[source]
	if provider == nil {
		return false
	}
	ss, ok := provider.feed.(mktfeed.StreamSymbols)
	if !ok {
		return true
	}
	streamed := ss.StreamingSymbols()
	if streamed == nil {
		return true
	}
	return slices.Contains(streamed, symbol)
}

func (o *Service) applyStreamedSymbols(source c.QuoteSource, streamed []string) {
	if streamed == nil {
		return
	}
	active := make(map[string]struct{}, len(streamed))
	for _, symbol := range streamed {
		active[symbol] = struct{}{}
	}
	for symbol, quote := range o.coveredSymbols {
		if quote.QuoteSource != source {
			continue
		}
		if _, ok := active[symbol]; !ok {
			delete(o.coveredSymbols, symbol)
			o.coverageChanged = true
			slog.Info("Yahoo quote fallback restored after stream removal", "symbol", symbol, "source", source)
		}
	}
}

func (o *Service) syncStreamedCoverage() {
	for source, provider := range o.feeds {
		if ss, ok := provider.feed.(mktfeed.StreamSymbols); ok {
			o.applyStreamedSymbols(source, ss.StreamingSymbols())
		}
	}
}

func (o *Service) flushCoverageChange() {
	if !o.coverageChanged {
		return
	}
	o.coverageChanged = false
	o.reconcileSymbols()
}

func fundamentalFromAssetQuote(symbol string, quote c.AssetQuote) Fundamental {
	if quote.Fundamental != nil {
		fundamental := *quote.Fundamental
		fundamental.Ticker = symbol
		return fundamental
	}
	return Fundamental{Ticker: symbol, Name: quote.Name}
}

func mergeYahooFundamental(previous Fundamental, symbol, incomingName string, incoming *c.Fundamental) (Fundamental, bool) {
	current := previous
	current.Ticker = symbol
	classificationChanged := incomingName != "" && incomingName != current.Name
	if incomingName != "" {
		current.Name = incomingName
	}
	if incoming != nil {
		if incoming.Name != "" {
			classificationChanged = classificationChanged || incoming.Name != current.Name
			current.Name = incoming.Name
		}
		if incoming.Sector != "" {
			classificationChanged = classificationChanged || incoming.Sector != current.Sector
			current.Sector = incoming.Sector
		}
		if incoming.Industry != "" {
			classificationChanged = classificationChanged || incoming.Industry != current.Industry
			current.Industry = incoming.Industry
		}
		if incoming.FiftyTwoWeekHigh != 0 {
			current.FiftyTwoWeekHigh = incoming.FiftyTwoWeekHigh
		}
		if incoming.FiftyTwoWeekLow != 0 {
			current.FiftyTwoWeekLow = incoming.FiftyTwoWeekLow
		}
	}
	return current, classificationChanged
}

// Fundamental returns the latest company metadata for symbol.
func (o *Service) Fundamental(symbol string) (Fundamental, bool) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	asset, ok := o.router.fundamentals[symbol]
	if !ok {
		return Fundamental{}, false
	}
	return fundamentalFromAssetQuote(symbol, asset), true
}

// Fundamentals returns a snapshot ordered by ticker.
func (o *Service) Fundamentals() []Fundamental {
	o.mu.RLock()
	defer o.mu.RUnlock()
	tickers := slices.Sorted(maps.Keys(o.router.fundamentals))
	fundamentals := make([]Fundamental, 0, len(tickers))
	for _, ticker := range tickers {
		fundamentals = append(fundamentals, fundamentalFromAssetQuote(ticker, o.router.fundamentals[ticker]))
	}
	return fundamentals
}

func (o *Service) routingUnion() map[string]struct{} {
	union := make(map[string]struct{})
	for sub := range o.subscribers {
		for symbol := range sub.symbols {
			union[symbol] = struct{}{}
		}
	}
	return union
}

func quoteSymbol(update c.QuoteUpdate) string {
	if update.Symbol != "" {
		return update.Symbol
	}
	return update.Meta.SymbolInSourceAPI
}
