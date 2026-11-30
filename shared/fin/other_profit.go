package fin

// OtherProfit supplies an optional profit source for position valuation.
type OtherProfit interface {
	Name() string
	Profit(ticker string) float64
}
