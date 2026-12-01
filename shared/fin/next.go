package fin

import (
	"context"
	"fmt"
	"math"
)

type NextHolding struct {
	Symbol          string
	Target          float64
	Shares          float64
	Price           float64
	AdditionalValue float64
}

type NextBudget struct {
	Amount         float64
	FixedOverspend float64
	OverspendRate  float64
	ForceSpend     bool
}

type NextTrade struct {
	Symbol           string  `json:"symbol"`
	Price            float64 `json:"price"`
	TargetAllocation float64 `json:"target_allocation"`
	AllocationBefore float64 `json:"allocation_before"`
	SharesToBuy      int64   `json:"shares_to_buy"`
	BudgetSpent      float64 `json:"budget_spent"`
	AllocationAfter  float64 `json:"allocation_after"`
}

type NextPlan struct {
	Budget     float64     `json:"budget"`
	TotalSpent float64     `json:"total_spent"`
	Rows       []NextTrade `json:"rows"`
}

// PlanNextTrades allocates whole shares by target shortfall, then spends the
// remainder one share at a time to minimize squared allocation error.
func PlanNextTrades(ctx context.Context, holdings []NextHolding, budget NextBudget) (NextPlan, error) {
	limit := budget.Amount + min(budget.FixedOverspend, budget.Amount*budget.OverspendRate)
	if !finite(budget.Amount) || !finite(budget.FixedOverspend) || !finite(budget.OverspendRate) ||
		!finite(limit) || budget.Amount < 0 || budget.FixedOverspend < 0 || budget.OverspendRate < 0 {
		return NextPlan{}, fmt.Errorf("invalid investment budget or overspend allowance")
	}
	plan := NextPlan{Budget: budget.Amount, Rows: make([]NextTrade, len(holdings))}
	values, total, err := allocationValues(holdings)
	if err != nil {
		return NextPlan{}, err
	}
	for i, h := range holdings {
		plan.Rows[i] = NextTrade{Symbol: h.Symbol, Price: h.Price, TargetAllocation: h.Target}
	}
	if !finite(total + limit) {
		return NextPlan{}, fmt.Errorf("portfolio value plus investment exceeds numeric limits")
	}

	shortfalls := make([]float64, len(holdings))
	var totalShortfall float64
	for i, h := range holdings {
		plan.Rows[i].AllocationBefore = allocationWeight(values[i], total)
		if h.Price > 0 {
			shortfalls[i] = max(0, h.Target*(total+budget.Amount)-values[i])
			totalShortfall += shortfalls[i]
		}
	}
	if !finite(totalShortfall) {
		return NextPlan{}, fmt.Errorf("portfolio shortfall exceeds numeric limits")
	}

	buy := func(i int, shares int64) {
		cost := float64(shares) * holdings[i].Price
		row := &plan.Rows[i]
		row.SharesToBuy += shares
		row.BudgetSpent += cost
		plan.TotalSpent += cost
		values[i] += cost
		total += cost
	}
	for i, shortfall := range shortfalls {
		if shortfall == 0 {
			continue
		}
		dollars := min(shortfall/totalShortfall*budget.Amount, budget.Amount-plan.TotalSpent)
		shares := math.Floor(dollars / holdings[i].Price)
		if shares >= 1<<53 {
			return NextPlan{}, fmt.Errorf("share count exceeds numeric limits for %q", holdings[i].Symbol)
		}
		if shares > 0 {
			buy(i, int64(shares))
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			return NextPlan{}, err
		}
		best, bestError := -1, math.Inf(1)
		for i, h := range holdings {
			if h.Price <= 0 || h.Price > limit-plan.TotalSpent {
				continue
			}
			if score := nextAllocationError(holdings, values, total, i, h.Price); score < bestError {
				best, bestError = i, score
			}
		}
		if best < 0 || (!budget.ForceSpend && bestError >= nextAllocationError(holdings, values, total, -1, 0)) {
			break
		}
		if plan.TotalSpent+holdings[best].Price == plan.TotalSpent || plan.Rows[best].SharesToBuy == 1<<53 {
			return NextPlan{}, fmt.Errorf("purchase exceeds numeric precision for %q", holdings[best].Symbol)
		}
		buy(best, 1)
	}
	for i := range plan.Rows {
		plan.Rows[i].AllocationAfter = allocationWeight(values[i], total)
	}
	return plan, nil
}

func allocationValues(holdings []NextHolding) ([]float64, float64, error) {
	values := make([]float64, len(holdings))
	var total float64
	for i, holding := range holdings {
		value := holding.Shares*holding.Price + holding.AdditionalValue
		if !finite(holding.Price) || !finite(value) || !finite(holding.Target) {
			return nil, 0, fmt.Errorf("invalid allocation inputs for %q", holding.Symbol)
		}
		values[i] = value
		total += value
	}
	return values, total, nil
}

func allocationWeight(value, total float64) float64 {
	if total == 0 {
		return 0
	}
	return value / total
}

func nextAllocationError(holdings []NextHolding, values []float64, total float64, index int, price float64) float64 {
	total += price
	if total <= 0 {
		return math.Inf(1)
	}
	var score float64
	for i, h := range holdings {
		value := values[i]
		if i == index {
			value += price
		}
		gap := value/total - h.Target
		score += gap * gap
	}
	return score
}
