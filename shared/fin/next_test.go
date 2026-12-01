package fin

import (
	"context"
	"testing"
)

func TestPlanNextTrades(t *testing.T) {
	for _, tc := range []struct {
		name         string
		sharesA      float64
		sharesB      float64
		price        float64
		budget       float64
		overspend    float64
		force        bool
		wantA, wantB int64
	}{
		{"proportional then greedy", 40, 60, 100, 2000, 500, true, 21, 1},
		{"strict stops at balance", 50, 50, 100, 150, 500, false, 0, 0},
		{"forced spends past balance", 50, 50, 100, 150, 500, true, 1, 0},
		{"percentage overspend", 50, 50, 80, 150, 500, true, 1, 1},
		{"fixed overspend caps", 50, 50, 80, 150, 5, true, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			holdings := []NextHolding{
				{Symbol: "A", Target: .5, Shares: tc.sharesA, Price: tc.price},
				{Symbol: "B", Target: .5, Shares: tc.sharesB, Price: tc.price},
			}
			plan, err := PlanNextTrades(t.Context(), holdings, NextBudget{tc.budget, tc.overspend, .1, tc.force})
			if err != nil {
				t.Fatal(err)
			}
			if plan.Rows[0].SharesToBuy != tc.wantA || plan.Rows[1].SharesToBuy != tc.wantB ||
				plan.TotalSpent != float64(tc.wantA+tc.wantB)*tc.price {
				t.Fatalf("plan = %+v", plan)
			}
			wantBefore := tc.sharesA / (tc.sharesA + tc.sharesB)
			wantAfter := (tc.sharesA + float64(tc.wantA)) / (tc.sharesA + tc.sharesB + float64(tc.wantA+tc.wantB))
			if plan.Rows[0].AllocationBefore != wantBefore || plan.Rows[0].AllocationAfter != wantAfter ||
				holdings[0].Shares != tc.sharesA || holdings[1].Shares != tc.sharesB {
				t.Fatalf("allocations = %+v, holdings = %+v", plan.Rows, holdings)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := PlanNextTrades(ctx, nil, NextBudget{}); err != context.Canceled {
		t.Fatalf("canceled plan error = %v", err)
	}
}
