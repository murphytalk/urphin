package mktfeed

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	c "github.com/murphytalk/urphin/internal"
)

type MktDataConfig struct {
	CachePath       string
	TargetCurrency  string
	FxPairs         []string
	Index           []string
	Cfg             *c.Config
	RandomMktData   bool
	RefreshInterval time.Duration
}

type MktDataFeed interface {
	Start(context.Context) error
	Snapshot(context.Context, bool) ([]c.QuoteUpdate, error)
	SetSymbols(context.Context, []string, int) error
	SetQuoteUpdates(chan<- c.QuoteUpdate)
	Stop() error
}

// VisibilityFeed receives ordered watchlist priorities without changing logical subscriptions.
type VisibilityFeed interface {
	SetVisibleSymbols(context.Context, []string) error
}

// PeriodicFeed can poll a subset of its logically subscribed symbols.
type PeriodicFeed interface {
	SetPeriodicSymbols(context.Context, []string) error
}

// StreamSymbols reports a streaming feed's server-acknowledged active symbol
// set so coverage can be released when capacity overflow, visibility eviction,
// or stream termination removes symbols. A nil slice means membership is
// unknown; a non-nil empty slice releases all coverage for the source.
type StreamSymbols interface {
	StreamingSymbols() []string
}

// StreamCoverageNotifier lets a streaming feed wake its consumer outside the
// shared error channel when active stream membership changes asynchronously
// (for example, on stream termination).
type StreamCoverageNotifier interface {
	SetCoverageChanged(func())
}

// StreamTracker stores a streaming feed's latest acknowledged symbol set and
// an optional change callback so feeds can expose StreamSymbols and
// StreamCoverageNotifier without duplicating atomic plumbing.
type StreamTracker struct {
	symbols  atomic.Pointer[[]string]
	onChange atomic.Pointer[func()]
}

// StreamingSymbols returns a copy of the latest acknowledged active symbols,
// or nil if no stream state has been published yet.
func (t *StreamTracker) StreamingSymbols() []string {
	ptr := t.symbols.Load()
	if ptr == nil {
		return nil
	}
	return slices.Clone(*ptr)
}

// SetCoverageChanged registers a callback invoked when Publish changes the
// acknowledged symbol set.
func (t *StreamTracker) SetCoverageChanged(notify func()) {
	if notify == nil {
		t.onChange.Store(nil)
		return
	}
	t.onChange.Store(&notify)
}

// Publish records symbols as the active stream set (non-nil even when empty)
// and invokes the change callback if membership changed.
func (t *StreamTracker) Publish(symbols []string) {
	next := make([]string, len(symbols))
	copy(next, symbols)
	previous := t.symbols.Swap(&next)
	if previous == nil || !slices.Equal(*previous, next) {
		if notify := t.onChange.Load(); notify != nil && *notify != nil {
			(*notify)()
		}
	}
}

// Capability is optional; feeds without it retain unrestricted routing for ordinary symbols.
type Capability interface {
	SupportsCurrency(string) bool
	SupportFx() bool
	SupportIndex() bool
}

// SymbolClass classifies a Yahoo-style ticker for provider routing.
type SymbolClass uint8

const (
	// SymbolEquity is a US-listed equity, including share-class suffixes
	// like BRK.B and BF.B.
	SymbolEquity SymbolClass = iota
	// SymbolForeign is a non-US listing (0700.HK, 7203.T, unknown suffix).
	SymbolForeign
	// SymbolCrypto is a base-quote pair like BTC-USD.
	SymbolCrypto
	// SymbolFuture is an expiring contract like ES=F.
	SymbolFuture
	// SymbolIndex is ^VIX or ^GSPC.
	SymbolIndex
	// SymbolFx is a Yahoo-style pair like EURUSD=X. Configured pairs are
	// six-letter strings (EURUSD) and are detected via the configured FX
	// set before classification, not by symbol shape.
	SymbolFx
)

// ClassifySymbol sorts Yahoo-style tickers by asset type. Stock feeds only
// take US equities; crypto, futures, indexes and FX stay Yahoo-only unless a
// feed declares the matching capability.
func ClassifySymbol(symbol string) SymbolClass {
	if strings.HasPrefix(symbol, "^") {
		return SymbolIndex
	}
	if index := strings.LastIndexByte(symbol, '='); index >= 0 {
		if strings.EqualFold(symbol[index+1:], "X") {
			return SymbolFx
		}
		return SymbolFuture
	}
	if strings.LastIndexByte(symbol, '-') > 0 {
		return SymbolCrypto
	}
	if index := strings.LastIndexByte(symbol, '.'); index >= 0 {
		// .US and single-letter .A/.B suffixes denote US equities (AAPL.US,
		// BRK.A, BRK.B, BF.B); every other suffix is a non-US market.
		switch strings.ToUpper(symbol[index+1:]) {
		case "US", "A", "B":
			return SymbolEquity
		default:
			return SymbolForeign
		}
	}
	return SymbolEquity
}

// TickerCurrency reads the app's Yahoo-style market suffix; unknown suffixes use Yahoo only.
func TickerCurrency(symbol string) string {
	index := strings.LastIndexByte(symbol, '.')
	if index < 0 {
		return "USD"
	}
	switch strings.ToUpper(symbol[index+1:]) {
	case "US", "A", "B":
		return "USD"
	case "HK":
		return "HKD"
	case "SH", "SS", "SZ":
		return "CNY"
	case "T":
		return "JPY"
	case "SI":
		return "SGD"
	default:
		return ""
	}
}

type MktFeedFactory func(mktCfg MktDataConfig, ctx context.Context, chanError chan error, chanQuotes chan c.QuoteUpdate) (MktDataFeed, error)

type MktFeedFactoryMap map[c.QuoteSource]MktFeedFactory
