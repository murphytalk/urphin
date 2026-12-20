package types

// UsablePrice applies the canonical QuotePrice.Usable rule to a bare price
// that carries no asset class, such as a cached last price or a one-shot
// provider lookup.
func UsablePrice(price float64) bool { return QuotePrice{Price: price}.Usable(AssetClassStock) }
