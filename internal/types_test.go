package types

import (
	"math"
	"strings"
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

func TestValidateTxMarkers(t *testing.T) {
	cases := []struct {
		name    string
		markers []TxMarker
		wantErr string
	}{
		{"empty", nil, ""},
		{"valid", []TxMarker{
			{PropName: "daily_buy", PropType: TxMarkerTypeBool},
			{PropName: "strategy", PropType: TxMarkerTypeList, PropValues: []string{"tqqq", "other"}},
		}, ""},
		{"no prop name", []TxMarker{{PropType: TxMarkerTypeBool}}, "prop-name is required"},
		{"duplicate prop name", []TxMarker{
			{PropName: "a", PropType: TxMarkerTypeBool},
			{PropName: "a", PropType: TxMarkerTypeBool},
		}, "duplicate prop-name"},
		{"unknown prop type", []TxMarker{{PropName: "a", PropType: "string"}}, "unknown prop-type"},
		{"bool with values", []TxMarker{{PropName: "a", PropType: TxMarkerTypeBool, PropValues: []string{"x"}}}, "takes no prop-values"},
		{"list without values", []TxMarker{{PropName: "a", PropType: TxMarkerTypeList}}, "requires prop-values"},
		{"empty value", []TxMarker{{PropName: "a", PropType: TxMarkerTypeList, PropValues: []string{""}}}, "must not be empty"},
		{"duplicate value", []TxMarker{{PropName: "a", PropType: TxMarkerTypeList, PropValues: []string{"x", "x"}}}, "duplicate prop-value"},
	}
	for _, tc := range cases {
		err := AppCfg{TxMarkers: tc.markers}.ValidateTxMarkers()
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: err = %v, want nil", tc.name, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: err = %v, want substring %q", tc.name, err, tc.wantErr)
		}
	}
}
