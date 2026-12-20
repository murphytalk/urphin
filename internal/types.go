package types

import (
	"math"
	"strings"
	"time"
)

// ParseCurrencyPair splits a configured six-letter currency pair symbol.
// shortcut: validates six-letter shape only, add ISO 4217 lookup if config gains external sources.
func ParseCurrencyPair(symbol string) (from, to string, ok bool) {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	if len(symbol) != 6 {
		return "", "", false
	}
	for _, r := range symbol {
		if r < 'A' || r > 'Z' {
			return "", "", false
		}
	}
	return symbol[:3], symbol[3:], true
}

type Cache interface {
	Get(key string, out any) bool
	Set(key string, value any, ttl time.Duration)
}

type MktFeedCfg struct {
	QuoteQueueSize int `yaml:"quote-queue-size"`
}

type GoogleCfg struct {
	PortfolioSheetID   string `yaml:"portfolio-sheet-id"`
	ServiceAccountFile string `yaml:"service-account-file"`
}

type AppCfg struct {
	// LogSize is the rotation threshold in megabytes; 0 (or absent) means
	// logging.DefaultMaxSize.
	LogSize int `yaml:"logSize"`
	// LogKeepDays is a pointer so an absent key stays distinct from a configured
	// 0: absent falls back to the default, while 0 keeps every rotated file, the
	// same meaning as lumberjack's MaxAge 0.
	LogKeepDays               *int        `yaml:"logKeepDays"`
	Cache                     string      `yaml:"cache"`
	Databackend               string      `yaml:"databackend"`
	MktFeed                   MktFeedCfg  `yaml:"mkt-feed"`
	Google                    *GoogleCfg  `yaml:"google"`
	MktDataFeed               QuoteSource `yaml:"mkt-data-feed"`
	RandomMktData             bool        `yaml:"random-mkt-data"`
	FxPairs                   []string    `yaml:"fx-pairs"`
	Index                     []string    `yaml:"index"`
	Theme                     string      `yaml:"theme"`
	PriceColors               string      `yaml:"price-colors"`
	MarketMoveValueCapPercent *float64    `yaml:"market-move-value-cap-percent"`
	MarketMoveDailyCapPercent *float64    `yaml:"market-move-daily-cap-percent"`
	MarketMoveCurve           string      `yaml:"market-move-curve"`
	WebPort                   int         `yaml:"web-port"`
	OptionMktDataFeed         QuoteSource `yaml:"option-mkt-data-feed"`
}

type Settings struct {
	RefreshInterval       int                        `yaml:"interval"`
	Separate              bool                       `yaml:"show-separator"`
	ExtraInfoExchange     bool                       `yaml:"show-tags"`
	ExtraInfoFundamentals bool                       `yaml:"show-fundamentals"`
	ShowSummary           bool                       `yaml:"show-summary"`
	ShowPositions         bool                       `yaml:"show-positions"`
	TableAlignment        string                     `yaml:"table-alignment"`
	Sort                  string                     `yaml:"sort"`
	SelectedWatchlist     string                     `yaml:"selected-watchlist"`
	FollowWatchlist       bool                       `yaml:"follow-watchlist"`
	BaseCurrency          string                     `yaml:"base-currency"`
	WatchlistFilters      map[string]WatchlistFilter `yaml:"watchlist-filters,omitempty"`
}

type WatchlistFilter struct {
	Enabled bool     `yaml:"enabled"`
	Tickers []string `yaml:"tickers"`
}

type KeySecretCfg struct {
	Key    string `yaml:"key"`
	Secret string `yaml:"secret"`
	Token  string `yaml:"token"`
}

type Config struct {
	App      AppCfg            `yaml:"app"`
	Postgres map[string]string `yaml:"postgres"`
	Alpaca   KeySecretCfg      `yaml:"alpaca"`
	Schwab   KeySecretCfg      `yaml:"schwab"`
	Longport KeySecretCfg      `yaml:"longport"`
}

type CurrencyRates map[string]CurrencyRate

type CurrencyRate struct {
	FromCurrency   string
	ToCurrency     string
	Rate           float64
	PricePrevClose float64
}

type Currency struct {
	FromCurrencyCode string
	ToCurrencyCode   string
	Rate             float64
}

type QuotePrice struct {
	Price          float64
	PricePrevClose float64
	PriceOpen      float64
	PriceDayHigh   float64
	PriceDayLow    float64
	Change         float64
	ChangePercent  float64
}

// Usable returns true when the price is a valid, positive, finite number.
// Certain asset classes (mutual funds, options, futures, bonds, metals, crypto)
// may have prices that are not meaningful for display; callers should check
// Usable before using the price for comparison or display.
func (qp QuotePrice) Usable(class AssetClass) bool {
	switch class {
	case AssetClassMutualFund, AssetClassOption, AssetClassFutures,
		AssetClassBond, AssetClassMetal, AssetClassCryptocurrency:
		return qp.Price > 0
	default:
		return qp.Price > 0 && !math.IsNaN(qp.Price) && !math.IsInf(qp.Price, 0)
	}
}

type QuoteExtended struct {
	MarketCap float64
	Volume    float64
}

// Fundamental contains ticker identity, classification, and 52-week range.
type Fundamental struct {
	Ticker           string
	Name             string
	Sector           string
	Industry         string
	FiftyTwoWeekHigh float64
	FiftyTwoWeekLow  float64
}

type QuoteFutures struct {
	SymbolUnderlying string
	IndexPrice       float64
	Basis            float64
	OpenInterest     float64
	Expiry           string
	ContractSize     float64
}

type AssetClass int

const (
	AssetClassCash AssetClass = iota
	AssetClassStock
	AssetClassETF
	AssetClassMutualFund
	AssetClassOption
	AssetClassFutures
	AssetClassBond
	AssetClassMetal
	AssetClassFx
	AssetClassCurrency
	AssetClassCryptocurrency
)

type QuoteSource string

const (
	QuoteSourceYahoo    QuoteSource = "yahoo"
	QuoteSourceCoinbase QuoteSource = "coinbase"
	QuoteSourceAlpaca   QuoteSource = "alpaca"
)

type ExchangeState int

const (
	ExchangeStateOpen ExchangeState = iota
	ExchangeStatePremarket
	ExchangeStatePostmarket
	ExchangeStateClosed
)

type Exchange struct {
	Name                    string
	Delay                   float64
	DelayText               string
	State                   ExchangeState
	IsActive                bool
	IsRegularTradingSession bool
}

type Meta struct {
	IsVariablePrecision bool
	OrderIndex          int
	SymbolInSourceAPI   string
}

type AssetQuote struct {
	Name          string
	Symbol        string
	Fundamental   *Fundamental
	Class         AssetClass
	Currency      Currency
	QuotePrice    QuotePrice
	QuoteExtended QuoteExtended
	QuoteFutures  QuoteFutures
	QuoteSource   QuoteSource
	Exchange      Exchange
	Meta          Meta
}

// QuoteUpdate is the owned transport form of an AssetQuote. A successful send
// transfers QuotePrice to the receiver; publishers must stop using it.
type QuoteUpdate struct {
	Name          string
	Symbol        string
	Fundamental   *Fundamental
	Class         AssetClass
	Currency      Currency
	QuotePrice    *QuotePrice
	QuoteExtended QuoteExtended
	QuoteFutures  QuoteFutures
	QuoteSource   QuoteSource
	Exchange      Exchange
	Meta          Meta
	Generation    int
	Revision      int64
}

// NewQuoteUpdate copies quote data and gives the transport its own price object.
func NewQuoteUpdate(quote AssetQuote, generation int, revision int64) QuoteUpdate {
	price := quote.QuotePrice
	var fundamental *Fundamental
	if quote.Fundamental != nil {
		value := *quote.Fundamental
		fundamental = &value
	}
	return QuoteUpdate{
		Name: quote.Name, Symbol: quote.Symbol, Fundamental: fundamental, Class: quote.Class,
		Currency: quote.Currency, QuotePrice: &price,
		QuoteExtended: quote.QuoteExtended, QuoteFutures: quote.QuoteFutures,
		QuoteSource: quote.QuoteSource, Exchange: quote.Exchange, Meta: quote.Meta,
		Generation: generation, Revision: revision,
	}
}

// Clone returns an independently owned transport payload.
func (quote QuoteUpdate) Clone() QuoteUpdate {
	if quote.QuotePrice != nil {
		price := *quote.QuotePrice
		quote.QuotePrice = &price
	}
	if quote.Fundamental != nil {
		fundamental := *quote.Fundamental
		quote.Fundamental = &fundamental
	}
	return quote
}

// ToAssetQuote builds receiver-local state. A nil price preserves a prior price
// and reports false when no prior price exists.
func (quote QuoteUpdate) ToAssetQuote(previous *AssetQuote) (AssetQuote, bool) {
	result := AssetQuote{
		Name: quote.Name, Symbol: quote.Symbol, Class: quote.Class,
		Currency: quote.Currency, QuoteExtended: quote.QuoteExtended,
		QuoteFutures: quote.QuoteFutures, QuoteSource: quote.QuoteSource,
		Exchange: quote.Exchange, Meta: quote.Meta,
	}
	if quote.Fundamental != nil {
		fundamental := *quote.Fundamental
		result.Fundamental = &fundamental
	} else if previous != nil && previous.Fundamental != nil {
		fundamental := *previous.Fundamental
		result.Fundamental = &fundamental
	}
	if quote.QuotePrice != nil {
		result.QuotePrice = *quote.QuotePrice
		return result, true
	}
	if previous != nil {
		result.QuotePrice = previous.QuotePrice
		return result, true
	}
	return result, false
}

type MessageUpdate[T any] struct {
	Data          T
	ID            string
	Sequence      int64
	VersionVector int
}

type MonitorCurrencyRate interface {
	Start() error
	SetTargetCurrency(targetCurrency string)
	Stop() error
}

// Lot represents a cost basis lot
type Lot struct {
	Symbol    string
	UnitCost  float64
	Quantity  float64
	FixedCost float64
}

type ConfigAssetGroup struct {
	Name      string
	Watchlist []string
	Lots      []Lot
}

type AssetGroup struct {
	ConfigAssetGroup
	SymbolsBySource []AssetGroupSymbolsBySource
}

type AssetGroupSymbolsBySource struct {
	Symbols []string
	Source  QuoteSource
}

type AssetGroupQuote struct {
	AssetGroup  AssetGroup
	AssetQuotes []AssetQuote
}

type PositionChange struct {
	Amount  float64
	Percent float64
}

type Position struct {
	Value       float64
	Cost        float64
	Quantity    float64
	UnitValue   float64
	UnitCost    float64 // VWAP per share, including fees.
	AvgCost     float64 // Net investment per remaining share, including fees.
	DayChange   PositionChange
	TotalChange PositionChange
	Weight      float64
}

type Asset struct {
	Name          string
	Symbol        string
	Fundamental   *Fundamental
	Class         AssetClass
	Currency      Currency
	Position      Position
	QuotePrice    QuotePrice
	QuoteExtended QuoteExtended
	QuoteFutures  QuoteFutures
	QuoteSource   QuoteSource
	Exchange      Exchange
	Meta          Meta
	// Portfolio/quote owners mark missing data; display consumers keep known costs.
	QuoteUnavailable    bool
	PositionUnavailable bool
	PositionError       bool
}
