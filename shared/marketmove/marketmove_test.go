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
		if got := r.ColorValue(.05, "neutral"); got != "neutral" {
			t.Fatalf("%s dead zone = %s", curve, got)
		}
		if a, b := r.ColorValue(2, "neutral"), r.ColorValue(-2, "neutral"); a == b {
			t.Fatalf("%s direction colors match", curve)
		}
		if got := r.ColorValue(99, "neutral"); got != "#00ff00" {
			t.Fatalf("%s cap = %s", curve, got)
		}
	}
	linear, _ := New(Config{Curve: "linear"})
	if got := linear.ColorValue(2, "#263342"); got != "#80a080" {
		t.Fatalf("linear 2%% = %s", got)
	}
	if got := linear.ColorValue(-2, "#263342"); got != "#a08080" {
		t.Fatalf("linear -2%% = %s", got)
	}
	if got := linear.ColorValue(math.NaN(), "#263342"); got != "#263342" {
		t.Fatalf("NaN = %s", got)
	}
}

func TestDailyTextGradient(t *testing.T) {
	cap := 2.0
	for _, curve := range []string{"linear", "sqrt", "tanh"} {
		r, err := New(Config{DailyCapPercent: &cap, Curve: curve})
		if err != nil {
			t.Fatal(err)
		}
		for _, test := range []struct {
			percent float64
			want    string
		}{
			{-100, "#ffffff"}, {-cap, "#ffffff"}, {cap, "#000000"}, {100, "#000000"},
			{0, "#ffffff"}, {DeadZone, "#ffffff"}, {-DeadZone, "#ffffff"},
			{math.NaN(), "#ffffff"}, {math.Inf(1), "#ffffff"}, {math.Inf(-1), "#ffffff"},
		} {
			if got := r.TextColorDaily(test.percent); got != test.want {
				t.Errorf("%s text at %v%% = %s; want %s", curve, test.percent, got, test.want)
			}
		}
		previous := "#ffffff"
		for _, percent := range []float64{-2, -1, -.5, .5, 1, 2} {
			got := r.TextColorDaily(percent)
			if got > previous {
				t.Errorf("%s text does not darken at %v%%: %s after %s", curve, percent, got, previous)
			}
			previous = got
		}
		if curve == "linear" {
			if r.TextColorDaily(1) != "#404040" || r.TextColorDaily(-1) != "#bfbfbf" {
				t.Fatal("linear text midpoint does not follow custom daily cap")
			}
		} else if r.TextColorDaily(1) == "#404040" {
			t.Errorf("%s text ignores configured curve", curve)
		}
	}
}

func TestPaletteValidation(t *testing.T) {
	for _, fixture := range []string{"", "other: {}", "default: {price_move_up_max: '#00ff00'}", "default: {price_move_up_max: '#00ff00', price_move_down_max: '#ff0000', extra: x}", "default:\n  price_move_up_max: '#00ff00'\n  price_move_up_max: '#ffffff'\n  price_move_down_max: '#ff0000'"} {
		if _, _, err := parsePalette([]byte(fixture), "fixture"); err == nil {
			t.Fatalf("accepted palette %q", fixture)
		}
	}
}

func TestTanhUsesDocumentedScale(t *testing.T) {
	want := []struct{ percent, intensity float64 }{{.05, 0}, {.1, .033}, {.4, .132}, {2, .593}, {3, .791}, {5, 1}, {100, 1}}
	for _, test := range want {
		if got := intensity(test.percent, 5, "tanh"); math.Abs(got-test.intensity) > .001 {
			t.Errorf("intensity(%v) = %.3f; want %.3f", test.percent, got, test.intensity)
		}
	}
}

func TestMovedColorsIgnoreRendererNeutralContext(t *testing.T) {
	r := Default()
	for _, percent := range []float64{-.4, -.05 - .01, .1, .4, 2, 3, 5} {
		dark := r.ColorValue(percent, "#b8b8b8")
		web := r.ColorValue(percent, "#263342")
		if dark != web {
			t.Errorf("%v%% color differs by renderer: TUI %s dashboard %s", percent, dark, web)
		}
	}
	if r.ColorValue(0, "#b8b8b8") == r.ColorValue(0, "#263342") {
		t.Error("flat neutral should retain renderer context")
	}
}

func TestValidation(t *testing.T) {
	zero := 0.0
	for _, cfg := range []Config{
		{ValueCapPercent: &zero}, {Curve: "bad"},
		{DailyCapPercent: func() *float64 { x := math.NaN(); return &x }()},
		{ValueCapPercent: func() *float64 { x := math.Inf(1); return &x }()},
		{DailyCapPercent: func() *float64 { x := -5.0; return &x }()},
		{ValueCapPercent: func() *float64 { x := DeadZone; return &x }()},
	} {
		if _, err := New(cfg); err == nil {
			t.Fatalf("accepted invalid config: %+v", cfg)
		}
	}
}

func TestCustomCap(t *testing.T) {
	cap := 10.0
	r, err := New(Config{ValueCapPercent: &cap, Curve: "linear"})
	if err != nil {
		t.Fatal(err)
	}
	if r.ValueCapPercent() != 10 || r.DailyCapPercent() != 1 || r.Curve() != "linear" || intensity(5, r.ValueCapPercent(), r.Curve()) != .5 {
		t.Fatalf("custom settings not applied: value cap=%v daily cap=%v curve=%s", r.ValueCapPercent(), r.DailyCapPercent(), r.Curve())
	}
}

func TestSeparateDefaultCaps(t *testing.T) {
	r := Default()
	if r.ValueCapPercent() != 10 || r.DailyCapPercent() != 1 {
		t.Fatalf("defaults: value=%v daily=%v", r.ValueCapPercent(), r.DailyCapPercent())
	}
	if intensity(1, r.ValueCapPercent(), r.Curve()) == intensity(1, r.DailyCapPercent(), r.Curve()) {
		t.Fatal("value and daily scales unexpectedly match")
	}
}

func TestDailyAndValueCapsResolveIndependently(t *testing.T) {
	daily, value := 1.0, 10.0
	r, err := New(Config{DailyCapPercent: &daily, ValueCapPercent: &value, Curve: "linear"})
	if err != nil {
		t.Fatal(err)
	}
	if r.ColorDaily(1, "#263342") != "#00ff00" || r.ColorValue(10, "#263342") != "#00ff00" {
		t.Fatal("each cap should reach its endpoint independently")
	}
	if r.ColorDaily(.5, "#263342") == r.ColorValue(.5, "#263342") {
		t.Fatal("same percentage should have distinct intensity under distinct caps")
	}
}
