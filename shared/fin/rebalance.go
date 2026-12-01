package fin

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
)

const rebalanceTolerance = 0.005

type RebalanceTrade struct {
	Symbol              string  `json:"symbol"`
	Price               float64 `json:"price"`
	CurrentAllocation   float64 `json:"current_allocation"`
	TargetAllocation    float64 `json:"target_allocation"`
	Gap                 float64 `json:"gap"`
	SellShares          float64 `json:"sell_shares"`
	SellValue           float64 `json:"sell_value"`
	WholeBuyShares      float64 `json:"whole_buy_shares"`
	WholeBuyValue       float64 `json:"whole_buy_value"`
	FractionalBuyShares float64 `json:"fractional_buy_shares"`
	FractionalBuyValue  float64 `json:"fractional_buy_value"`
}

type RebalancePlan struct {
	OverspendRate   float64          `json:"overspend_rate"`
	FixedOverspend  float64          `json:"fixed_overspend"`
	SellProceeds    float64          `json:"sell_proceeds"`
	WholeBuyBudget  float64          `json:"whole_buy_budget"`
	WholeSpent      float64          `json:"whole_spent"`
	FractionalSpent float64          `json:"fractional_spent"`
	LockedValue     float64          `json:"locked_value"`
	SkippedSymbols  []string         `json:"skipped_symbols"`
	Rows            []RebalanceTrade `json:"rows"`
	Message         string           `json:"message,omitempty"`
}

// PlanRebalance funds purchases with sales of overweight holdings. Only the
// whole-share strategy can spend above the sale proceeds.
func PlanRebalance(ctx context.Context, holdings []NextHolding, overspendRate, fixedOverspend float64) (RebalancePlan, error) {
	if !finite(overspendRate) || !finite(fixedOverspend) || overspendRate < 0 || fixedOverspend < 0 {
		return RebalancePlan{}, fmt.Errorf("invalid overspend allowance")
	}
	if err := ctx.Err(); err != nil {
		return RebalancePlan{}, err
	}
	plan := RebalancePlan{
		OverspendRate: overspendRate, FixedOverspend: fixedOverspend,
		Rows: []RebalanceTrade{}, SkippedSymbols: []string{},
	}
	if len(holdings) == 0 {
		plan.Message = "No portfolio data found."
		return plan, nil
	}
	values, total, err := allocationValues(holdings)
	if err != nil {
		return RebalancePlan{}, err
	}
	if !finite(total) {
		return RebalancePlan{}, fmt.Errorf("portfolio value exceeds numeric limits")
	}

	trades := make([]RebalanceTrade, len(holdings))
	shortfalls := make([]float64, len(holdings))
	var totalShortfall float64
	for i, holding := range holdings {
		if err := ctx.Err(); err != nil {
			return RebalancePlan{}, err
		}
		if holding.Price <= 0 {
			plan.SkippedSymbols = append(plan.SkippedSymbols, holding.Symbol)
			continue
		}
		if total <= 0 {
			continue
		}
		allocation := allocationWeight(values[i], total)
		gap := allocation - holding.Target
		excess := values[i] - holding.Target*total
		if !finite(gap) || !finite(excess) {
			return RebalancePlan{}, fmt.Errorf("allocation gap exceeds numeric limits for %q", holding.Symbol)
		}
		trade := &trades[i]
		*trade = RebalanceTrade{
			Symbol: holding.Symbol, Price: holding.Price, CurrentAllocation: allocation,
			TargetAllocation: holding.Target, Gap: gap,
		}
		switch {
		case allocation > holding.Target+rebalanceTolerance && excess > 0:
			sharesAtTarget := math.Floor(excess / holding.Price)
			trade.SellShares = min(max(0, holding.Shares), sharesAtTarget)
			trade.SellValue = trade.SellShares * holding.Price
			plan.SellProceeds += trade.SellValue
			plan.LockedValue += (sharesAtTarget - trade.SellShares) * holding.Price
		case allocation < holding.Target-rebalanceTolerance && excess < 0:
			shortfalls[i] = -excess
			totalShortfall += shortfalls[i]
		}
	}
	if !finite(totalShortfall) || !finite(plan.SellProceeds) || !finite(plan.LockedValue) {
		return RebalancePlan{}, fmt.Errorf("rebalance totals exceed numeric limits")
	}
	switch {
	case totalShortfall <= 0:
		plan.Message = "No underweight positions — portfolio already balanced."
		return plan, nil
	case plan.SellProceeds <= 0:
		plan.Message = "Underweight positions exist but nothing to sell — rebalance requires external cash (use NEXT)."
		return plan, nil
	}

	allowance := min(fixedOverspend, plan.SellProceeds*overspendRate)
	plan.WholeBuyBudget = min(totalShortfall, plan.SellProceeds+allowance)
	fractionalBudget := min(totalShortfall, plan.SellProceeds)
	for i, trade := range trades {
		if err := ctx.Err(); err != nil {
			return RebalancePlan{}, err
		}
		if shortfall := shortfalls[i]; shortfall > 0 {
			fraction := shortfall / totalShortfall
			trade.WholeBuyShares = math.Floor(min(shortfall, fraction*plan.WholeBuyBudget) / trade.Price)
			trade.WholeBuyValue = trade.WholeBuyShares * trade.Price
			trade.FractionalBuyValue = min(shortfall, fraction*fractionalBudget)
			trade.FractionalBuyShares = trade.FractionalBuyValue / trade.Price
			if !finite(trade.WholeBuyValue) || !finite(trade.FractionalBuyShares) {
				return RebalancePlan{}, fmt.Errorf("buy amount exceeds numeric limits for %q", trade.Symbol)
			}
			plan.WholeSpent += trade.WholeBuyValue
			plan.FractionalSpent += trade.FractionalBuyValue
		}
		if trade.SellShares > 0 || trade.FractionalBuyShares > 0 || trade.WholeBuyShares > 0 {
			plan.Rows = append(plan.Rows, trade)
		}
	}
	slices.SortFunc(plan.Rows, func(a, b RebalanceTrade) int {
		if (a.SellShares > 0) != (b.SellShares > 0) {
			if a.SellShares > 0 {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Symbol, b.Symbol)
	})
	return plan, nil
}
