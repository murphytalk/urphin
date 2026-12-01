package fin

import (
	"math"
	"strings"
	"testing"
)

func TestPlanRebalanceCapsBuyBudgets(t *testing.T) {
	for _, tc := range []struct {
		name        string
		fixed       float64
		targetB     float64
		targetC     float64
		budget      float64
		wholeShares float64
	}{
		{"fixed cap", 500, .60, .40, 8000, 32},
		{"custom cap", 200, .60, .40, 7700, 30},
		{"percent cap", 900, .60, .40, 8250, 33},
		{"shortfall cap", 500, .40, .38, 7800, 26},
	} {
		t.Run(tc.name, func(t *testing.T) {
			holdings := []NextHolding{
				{Symbol: "C", Target: tc.targetC, Price: 100},
				{Symbol: "B", Target: tc.targetB, Price: 150},
				{Symbol: "Z", Target: .25, Shares: 100, Price: 100},
			}
			plan, err := PlanRebalance(t.Context(), holdings, .10, tc.fixed)
			if err != nil {
				t.Fatal(err)
			}
			if plan.SellProceeds != 7500 || plan.WholeBuyBudget != tc.budget || len(plan.Rows) != 3 ||
				plan.Rows[0].Symbol != "Z" || plan.Rows[0].SellShares != 75 || plan.Rows[1].Symbol != "B" ||
				plan.Rows[1].WholeBuyShares != tc.wholeShares || math.Abs(plan.FractionalSpent-7500) > 1e-9 ||
				plan.WholeSpent > plan.WholeBuyBudget {
				t.Fatalf("unexpected plan: %+v", plan)
			}
		})
	}
}

func TestPlanRebalanceCapsSalesAtOwnedSharesAndSkipsMissingPrices(t *testing.T) {
	holdings := []NextHolding{
		{Symbol: "A", Target: .05, Shares: 1.5, Price: 100, AdditionalValue: 850},
		{Symbol: "B", Target: .95, Shares: 10, Price: 100},
		{Symbol: "ZERO", Shares: 10},
	}
	plan, err := PlanRebalance(t.Context(), holdings, .1, 500)
	if err != nil {
		t.Fatal(err)
	}
	if plan.SellProceeds != 150 || plan.LockedValue != 750 || len(plan.Rows) != 2 ||
		plan.Rows[0].SellShares != 1.5 || plan.Rows[1].WholeBuyShares != 1 || plan.Rows[1].FractionalBuyShares != 1.5 ||
		len(plan.SkippedSymbols) != 1 || plan.SkippedSymbols[0] != "ZERO" || holdings[0].Shares != 1.5 {
		t.Fatalf("unexpected plan: %+v", plan)
	}
}

func TestPlanRebalanceReportsWhenNoTradesCanBePlanned(t *testing.T) {
	for _, tc := range []struct {
		name     string
		holdings []NextHolding
		message  string
	}{
		{"empty", nil, "No portfolio data"},
		{"within tolerance", []NextHolding{
			{Target: .50, Shares: 101, Price: 50},
			{Target: .50, Shares: 99, Price: 50},
		}, "already balanced"},
		{"unfunded", []NextHolding{
			{Target: .10, Price: 100, AdditionalValue: 1000},
			{Target: .90, Price: 100},
		}, "requires external cash"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := PlanRebalance(t.Context(), tc.holdings, .1, 500)
			if err != nil || !strings.Contains(plan.Message, tc.message) || len(plan.Rows) != 0 {
				t.Fatalf("plan = %+v, error = %v", plan, err)
			}
		})
	}
}
