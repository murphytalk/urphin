package marketmove

import (
	"math"
	"testing"
)

func TestFixedScaleAndCurves(t *testing.T) {
	for _, curve := range []string{"linear", "sqrt", "tanh"} {
		r, err := New(Config{Curve: curve})
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Color(.05, "neutral"); got != "neutral" {
			t.Fatalf("%s dead zone = %s", curve, got)
		}
		if a, b := r.Color(2, "neutral"), r.Color(-2, "neutral"); a == b {
			t.Fatalf("%s direction colors match", curve)
		}
		if got := r.Color(99, "neutral"); got != "#00ff00" {
			t.Fatalf("%s cap = %s", curve, got)
		}
	}
	linear, _ := New(Config{Curve: "linear"})
	if got := linear.Color(2, "#263342"); got != "#178528" {
		t.Fatalf("linear 2%% = %s", got)
	}
	if got := linear.Color(-2, "#263342"); got != "#7d1f28" {
		t.Fatalf("linear -2%% = %s", got)
	}
	if got := linear.Color(math.NaN(), "#263342"); got != "#263342" {
		t.Fatalf("NaN = %s", got)
	}
}

func TestPaletteValidation(t *testing.T) {
	for _, fixture := range []string{"", "other: {}", "default: {price_move_up_max: '#00ff00'}", "default: {price_move_up_max: '#00ff00', price_move_down_max: '#ff0000', extra: x}"} {
		if _, _, err := parsePalette([]byte(fixture), "fixture"); err == nil {
			t.Fatalf("accepted palette %q", fixture)
		}
	}
}

func TestValidation(t *testing.T) {
	zero := 0.0
	for _, cfg := range []Config{{CapPercent: &zero}, {Curve: "bad"}, {CapPercent: func() *float64 { x := math.NaN(); return &x }()}} {
		if _, err := New(cfg); err == nil {
			t.Fatalf("accepted invalid config: %+v", cfg)
		}
	}
}
