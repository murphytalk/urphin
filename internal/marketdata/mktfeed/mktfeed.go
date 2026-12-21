package mktfeed

import (
	"context"
	"strings"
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
		// Single-letter .A/..B suffixes are the US share-class convention
		// (BRK.A, BRK.B, BF.B); every other suffix is a non-US market.
		switch strings.ToUpper(symbol[index+1:]) {
		case "A", "B":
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
