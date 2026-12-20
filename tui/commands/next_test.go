package commands

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	databackend "github.com/murphytalk/urphin/data/backend"
	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/theme"
	"github.com/murphytalk/urphin/shared/fin"
	"github.com/murphytalk/urphin/tui/setup"
)

func TestNextParseAndRegistration(t *testing.T) {
	const usage = "NEXT [<amount> [<fixed_over_spend_amount> [<force_spend>]] | <force_spend>]"
	if got := Usage("NEXT"); got != usage {
		t.Fatalf("NEXT usage = %q, want %q", got, usage)
	}
	for _, tc := range []struct {
		line, amount, fixed, force string
	}{
		{"NEXT", "", "", ""},
		{"next 1", "1", "", ""},
		{"NEXT 1000 200", "1000", "200", ""},
		{"NEXT 1000 200 false", "1000", "200", "FALSE"},
		{"NEXT 1000 200 0", "1000", "200", "0"},
		{"NEXT no", "", "", "NO"},
	} {
		name, args, err := Parse(tc.line)
		if err != nil || name != "NEXT" || args["amount"] != tc.amount ||
			args["fixed_over_spend_amount"] != tc.fixed || args["force_spend"] != tc.force {
			t.Errorf("Parse(%q) = %s, %v, %v", tc.line, name, args, err)
		}
	}
	t.Setenv("OVERSPEND", "0.1")
	app := &setup.AppCtx{Cfg: &c.Config{App: c.AppCfg{
		Google: &c.GoogleCfg{ServiceAccountFile: filepath.Join(t.TempDir(), "missing.json")},
	}}}
	if _, err := RunCmd(t.Context(), app, "NEXT", nil, true); err == nil || !strings.Contains(err.Error(), "app.google.portfolio-sheet-id") {
		t.Fatalf("missing spreadsheet ID error = %v", err)
	}
	app.Cfg.App.Google.PortfolioSheetID = "test-sheet"
	if _, err := RunCmd(t.Context(), app, "NEXT", nil, true); err == nil || !strings.Contains(err.Error(), "read Google credentials file") {
		t.Fatalf("missing credentials error = %v", err)
	}
	if _, err := RunTUI(t.Context(), app, "NEXT", map[string]string{"force_spend": "2"}); err == nil || !strings.Contains(err.Error(), "force_spend") {
		t.Fatalf("invalid force spend error = %v", err)
	}
}

func TestNextUsesSheetTargetsBackendSharesAndCurrentPrices(t *testing.T) {
	t.Setenv("OVERSPEND", "0.1")
	app := &setup.AppCtx{
		GetLastPrice: posPrices(map[string]float64{"AAA": 100, "BBB": 100}),
		Cfg: &c.Config{App: c.AppCfg{
			Google: &c.GoogleCfg{ServiceAccountFile: "test.json", PortfolioSheetID: "test-sheet"},
		}},
		Styles: theme.BuildStyles(theme.Default(), ""),
	}
	backend := &posTestBackend{positions: map[string]databackend.Position{
		"AAA": {Shares: 40},
		"BBB": {Shares: 59},
	}}
	app.Db = backend
	cmd := &NextCmd{readValues: func(_ context.Context, id, name string) ([][]any, error) {
		if id != "test-sheet" || name != "REBALANCE" {
			t.Fatalf("read %q, %q", id, name)
		}
		return [][]any{
			{"BBB", "50%", "60", "$1", "", "$100.00"},
			{},
			{"AAA", "50%", "40", "$1"},
		}, nil
	}}
	args := map[string]string{"amount": "2000", "fixed_over_spend_amount": "0", "force_spend": "NO"}
	output, err := cmd.Execute(t.Context(), app, args, true)
	if err != nil {
		t.Fatal(err)
	}
	var plan fin.NextPlan
	if err := json.Unmarshal([]byte(output), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.TotalSpent != 2000 || len(plan.Rows) != 2 ||
		plan.Rows[0] != (fin.NextTrade{
			Symbol: "AAA", Price: 100, TargetAllocation: .5, AllocationBefore: .4,
			SharesToBuy: 20, BudgetSpent: 2000, AllocationAfter: .5,
		}) {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	for _, broker := range backend.brokers {
		if broker != nil {
			t.Fatal("position lookup must include all brokers")
		}
	}
	app.GetLastPrice = nil
	app.MktData = &posMarketData{prices: map[string]float64{"AAA": 100, "BBB": 100}}
	result, err := cmd.ExecuteTUI(t.Context(), app, args)
	if err != nil || result.Table == nil || result.Content != "Investment Budget: $2,000.00" ||
		!strings.Contains(result.Table.View(), "Alloc After") || !strings.Contains(result.Table.View(), "Total Spent") {
		t.Fatalf("TUI result = %+v, %v", result, err)
	}

	backend.err = errors.New("holdings unavailable")
	fallback, err := cmd.plan(t.Context(), app, args)
	if err != nil || fallback.Rows[0].AllocationBefore != 4000.0/10100 {
		t.Fatalf("sheet shares fallback = %+v, %v", fallback, err)
	}
}

func TestPriceAllocationHoldingsDeduplicatesSymbols(t *testing.T) {
	holdings := []fin.NextHolding{{Symbol: "AAA"}, {Symbol: "AAA"}}
	var requested []string
	app := &setup.AppCtx{GetLastPrice: func(_ context.Context, symbols []string) (map[string]float64, error) {
		requested = append(requested, symbols...)
		return map[string]float64{"AAA": 10}, nil
	}}
	if err := priceAllocationHoldings(t.Context(), app, holdings, true); err != nil {
		t.Fatal(err)
	}
	if len(requested) != 1 || requested[0] != "AAA" {
		t.Fatalf("price lookup requested %v, want one AAA", requested)
	}
	for _, holding := range holdings {
		if holding.Price != 10 {
			t.Fatalf("holding price = %v", holding.Price)
		}
	}
}

func TestPriceAllocationHoldingsDeduplicatesStrictSymbols(t *testing.T) {
	holdings := []fin.NextHolding{{Symbol: "AAA"}, {Symbol: "AAA"}}
	var requested []string
	app := &setup.AppCtx{GetLastPrice: func(_ context.Context, symbols []string) (map[string]float64, error) {
		requested = append(requested, symbols...)
		return map[string]float64{"AAA": 10}, nil
	}}
	if err := priceAllocationHoldings(t.Context(), app, holdings, false); err != nil {
		t.Fatal(err)
	}
	if len(requested) != 1 || requested[0] != "AAA" {
		t.Fatalf("price lookup requested %v, want one AAA", requested)
	}
	for _, holding := range holdings {
		if holding.Price != 10 {
			t.Fatalf("holding price = %v", holding.Price)
		}
	}
}
