package mktfeed

import "testing"

func TestTickerCurrency(t *testing.T) {
	for symbol, want := range map[string]string{
		"AAPL": "USD", "AAPL.US": "USD", "BRK.B": "USD", "BRK.A": "USD", "BF.B": "USD",
		"0700.HK": "HKD", "600519.SS": "CNY",
		"002472.SZ": "CNY", "7203.T": "JPY", "D05.SI": "SGD", "UNKNOWN.L": "",
	} {
		if got := TickerCurrency(symbol); got != want {
			t.Errorf("TickerCurrency(%q) = %q, want %q", symbol, got, want)
		}
	}
}

// TestClassifySymbol pins the provider-routing matrix from review plan Step 4:
// US share classes stream on stock feeds while crypto, futures, indexes,
// foreign listings and FX pairs stay Yahoo-only. Configured six-letter FX
// pairs (EURUSD) are detected via the configured FX set before
// classification, so their shape classification is irrelevant.
func TestClassifySymbol(t *testing.T) {
	for symbol, want := range map[string]SymbolClass{
		"AAPL":       SymbolEquity,
		"AAPL.US":    SymbolEquity,
		"BRK.B":      SymbolEquity,
		"BF.B":       SymbolEquity,
		"BRK.A":      SymbolEquity,
		"BTC-USD":    SymbolCrypto,
		"ETH-USD":    SymbolCrypto,
		"ES=F":       SymbolFuture,
		"^VIX":       SymbolIndex,
		"^GSPC":      SymbolIndex,
		"0700.HK":    SymbolForeign,
		"7203.T":     SymbolForeign,
		"UNKNOWN.QQ": SymbolForeign,
		"EURUSD=X":   SymbolFx,
		"USDJPY=X":   SymbolFx,
	} {
		if got := ClassifySymbol(symbol); got != want {
			t.Errorf("ClassifySymbol(%q) = %d, want %d", symbol, got, want)
		}
	}
}
