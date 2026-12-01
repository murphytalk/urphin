package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/murphytalk/urphin/internal/theme"
	"github.com/murphytalk/urphin/internal/util"
	"github.com/murphytalk/urphin/shared/fin"
	"github.com/murphytalk/urphin/shared/portfolio"
	"github.com/murphytalk/urphin/tui/setup"
)

type RebalanceCmd struct {
	readValues portfolio.AllocationSheetReader
}

func (*RebalanceCmd) Name() string { return "REBALANCE" }

func (cmd *RebalanceCmd) Execute(ctx context.Context, app *setup.AppCtx, args map[string]string, jsonOutput bool) (string, error) {
	pct, fixed := 10.0, 500.0
	for key, raw := range args {
		switch key {
		case "pct", "fixed_over_spend_amount":
			value, err := nextNumber(raw)
			if err != nil || value < 0 {
				return "", fmt.Errorf("REBALANCE %s must be a finite nonnegative number", key)
			}
			if key == "pct" {
				pct = value
			} else {
				fixed = value
			}
		default:
			return "", fmt.Errorf("unexpected REBALANCE argument %q", key)
		}
	}
	holdings, err := loadAllocationHoldings(ctx, app, cmd.readValues)
	if err != nil {
		return "", fmt.Errorf("REBALANCE %w", err)
	}
	if err := priceAllocationHoldings(ctx, app, holdings, true); err != nil {
		return "", fmt.Errorf("REBALANCE prices: %w", err)
	}
	plan, err := fin.PlanRebalance(ctx, holdings, pct/100, fixed)
	if err != nil {
		return "", fmt.Errorf("REBALANCE allocation: %w", err)
	}
	if jsonOutput {
		output, err := json.Marshal(plan)
		return string(output), err
	}
	return renderRebalance(plan, app.Styles), nil
}

func renderRebalance(plan fin.RebalancePlan, styles theme.Styles) string {
	sections := []string{}
	if plan.Message != "" {
		sections = append(sections, plan.Message)
	} else {
		title := fmt.Sprintf("Rebalance Plan — Whole Shares (overspend: %g%%, max %s)",
			plan.OverspendRate*100, rebalanceMoney(plan.FixedOverspend))
		sections = append(sections,
			title+"\n"+rebalanceTable(plan, false, styles),
			"Rebalance Plan — Fractional Shares\n"+rebalanceTable(plan, true, styles))
	}
	if len(plan.SkippedSymbols) > 0 {
		sections = append(sections, "No price data, excluded from plan: "+strings.Join(plan.SkippedSymbols, ", "))
	}
	if plan.LockedValue > 100 {
		sections = append(sections, rebalanceMoney(plan.LockedValue)+" of overweight value is locked in non-tradable holdings.")
	}
	if plan.Message == "" {
		sections = append(sections, "Additional value cannot be rebalanced through share trades.")
	}
	return strings.Join(sections, "\n\n")
}

func rebalanceTable(plan fin.RebalancePlan, fractional bool, styles theme.Styles) string {
	headers := []string{"Symbol", "Price", "Current Alloc", "Target Alloc", "Gap", "Action", "Shares", "Value"}
	rows := make([][]string, 0, len(plan.Rows)+3)
	for _, trade := range plan.Rows {
		buyShares, buyValue := trade.WholeBuyShares, trade.WholeBuyValue
		if fractional {
			buyShares, buyValue = trade.FractionalBuyShares, trade.FractionalBuyValue
		}
		var action, shares, value string
		switch {
		case trade.SellShares > 0:
			action = "SELL"
			shares = strconv.FormatFloat(trade.SellShares, 'f', -1, 64)
			value = rebalanceMoney(trade.SellValue)
		case buyShares > 0:
			action = "BUY"
			if fractional {
				shares = fmt.Sprintf("%.4f", buyShares)
			} else {
				shares = fmt.Sprintf("%.0f", buyShares)
			}
			value = rebalanceMoney(buyValue)
		}
		rows = append(rows, []string{
			trade.Symbol, rebalanceMoney(trade.Price),
			fmt.Sprintf("%.2f%%", trade.CurrentAllocation*100),
			fmt.Sprintf("%.2f%%", trade.TargetAllocation*100),
			fmt.Sprintf("%+.2f%%", trade.Gap*100), action, shares, value,
		})
	}
	rows = append(rows, []string{"From Sells", "", "", "", "", "", "", rebalanceMoney(plan.SellProceeds)})
	spent := plan.FractionalSpent
	if !fractional {
		rows = append(rows, []string{"Buy Budget", "", "", "", "", "", "", rebalanceMoney(plan.WholeBuyBudget)})
		spent = plan.WholeSpent
	}
	rows = append(rows, []string{"Actual Spent", "", "", "", "", "", "", rebalanceMoney(spent)})
	return allocationTable(headers, rows, styles).View()
}

func rebalanceMoney(value float64) string {
	return "$" + util.ConvertFloatToStringWithThousandsSeparator(value, false)
}
