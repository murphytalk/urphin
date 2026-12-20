package types

import (
	"math"
	"testing"
)

func TestQuotePriceUsable(t *testing.T) {
	classes := []struct {
		name  string
		class AssetClass
	}{
		{"cash", AssetClassCash},
		{"stock", AssetClassStock},
		{"etf", AssetClassETF},
		{"mutualfund", AssetClassMutualFund},
		{"option", AssetClassOption},
		{"futures", AssetClassFutures},
		{"bond", AssetClassBond},
		{"metal", AssetClassMetal},
		{"crypto", AssetClassCryptocurrency},
		{"fx", AssetClassFx},
		{"currency", AssetClassCurrency},
	}
	cases := []struct {
		name  string
		price float64
		want  func(class AssetClass) bool
	}{
		{"positive", 12.5, func(AssetClass) bool { return true }},
		{"zero", 0, func(AssetClass) bool { return false }},
		{"negative", -3.25, func(class AssetClass) bool { return class == AssetClassFutures }},
		{"NaN", math.NaN(), func(AssetClass) bool { return false }},
		{"+Inf", math.Inf(1), func(AssetClass) bool { return false }},
		{"-Inf", math.Inf(-1), func(AssetClass) bool { return false }},
	}
	for _, tc := range cases {
		for _, cl := range classes {
			got := (QuotePrice{Price: tc.price}).Usable(cl.class)
			if want := tc.want(cl.class); got != want {
				t.Errorf("Usable(%s, %s=%v) = %v, want %v", cl.name, tc.name, tc.price, got, want)
			}
		}
	}
}
