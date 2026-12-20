package types

// UsablePrice is the canonical rule for a bare price that carries no asset
// class: cached last prices, one-shot provider lookups, and command and
// shared/fin math. Such a price is usable when it is finite and strictly
// positive. A negative price is usable only where the class is known, through
// QuotePrice.Usable(class), because command and fin arithmetic cannot value it.
func UsablePrice(price float64) bool { return QuotePrice{Price: price}.Usable(AssetClassStock) }
