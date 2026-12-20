package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/evertras/bubble-table/table"
	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/theme"
	"github.com/murphytalk/urphin/internal/util"
	"github.com/murphytalk/urphin/shared/fin"
	"github.com/murphytalk/urphin/shared/portfolio"
	"github.com/murphytalk/urphin/tui/setup"
)

type NextCmd struct {
	readValues portfolio.AllocationSheetReader
}

func (*NextCmd) Name() string { return "NEXT" }

func (cmd *NextCmd) Execute(ctx context.Context, app *setup.AppCtx, args map[string]string, jsonOutput bool) (string, error) {
	plan, err := cmd.plan(ctx, app, args)
	if err != nil {
		return "", err
	}
	if jsonOutput {
		output, err := json.Marshal(plan)
		return string(output), err
	}
	title, model := nextTable(plan, app.Styles)
	return title + "\n" + model.View(), nil
}

func (cmd *NextCmd) ExecuteTUI(ctx context.Context, app *setup.AppCtx, args map[string]string) (TUIResult, error) {
	plan, err := cmd.plan(ctx, app, args)
	if err != nil {
		return TUIResult{}, err
	}
	title, model := nextTable(plan, app.Styles)
	return TUIResult{Content: title, Table: &model}, nil
}

func (cmd *NextCmd) plan(ctx context.Context, app *setup.AppCtx, args map[string]string) (fin.NextPlan, error) {
	budget, err := nextBudget(args)
	if err != nil {
		return fin.NextPlan{}, err
	}
	holdings, err := loadAllocationHoldings(ctx, app, cmd.readValues)
	if err != nil {
		return fin.NextPlan{}, fmt.Errorf("NEXT %w", err)
	}
	if err := priceAllocationHoldings(ctx, app, holdings, false); err != nil {
		return fin.NextPlan{}, fmt.Errorf("NEXT prices: %w", err)
	}
	plan, err := fin.PlanNextTrades(ctx, holdings, budget)
	if err != nil {
		return fin.NextPlan{}, fmt.Errorf("NEXT allocation: %w", err)
	}
	slices.SortFunc(plan.Rows, func(a, b fin.NextTrade) int { return strings.Compare(a.Symbol, b.Symbol) })
	return plan, nil
}

func loadAllocationHoldings(ctx context.Context, app *setup.AppCtx, readValues portfolio.AllocationSheetReader) ([]fin.NextHolding, error) {
	if app.Cfg == nil {
		return nil, fmt.Errorf("requires app.google.service-account-file")
	}
	holdings := []fin.NextHolding{}
	err := portfolio.ReadAllocationRows(ctx, app.Cfg.App.Google, readValues, func(row portfolio.AllocationRow) error {
		target, err := nextTarget(row.Cell(1))
		if err != nil {
			return fmt.Errorf("invalid target allocation in REBALANCE row %d", row.Number)
		}
		adjustment, err := row.AdditionalValue()
		if err != nil {
			return err
		}
		position, err := row.Position(ctx, app.Db)
		if err != nil {
			return err
		}
		holdings = append(holdings, fin.NextHolding{Symbol: row.Symbol, Target: target, Shares: position.Shares, AdditionalValue: adjustment})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return holdings, nil
}

func priceAllocationHoldings(ctx context.Context, app *setup.AppCtx, holdings []fin.NextHolding, allowMissing bool) error {
	if len(holdings) == 0 {
		return nil
	}
	symbols := make([]string, 0, len(holdings))
	seen := make(map[string]struct{}, len(holdings))
	for _, holding := range holdings {
		if _, ok := seen[holding.Symbol]; !ok {
			seen[holding.Symbol] = struct{}{}
			symbols = append(symbols, holding.Symbol)
		}
	}
	getPrices := positionPrices
	if allowMissing {
		getPrices = fetchPositionPrices
	}
	prices, err := getPrices(ctx, app, symbols)
	if err != nil && (!allowMissing || prices == nil) {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for i := range holdings {
		if price := prices[holdings[i].Symbol]; c.UsablePrice(price) {
			holdings[i].Price = price
		}
	}
	return nil
}

func nextBudget(args map[string]string) (fin.NextBudget, error) {
	budget := fin.NextBudget{Amount: 2500, FixedOverspend: 500, OverspendRate: 0.1, ForceSpend: true}
	for key, raw := range args {
		switch key {
		case "amount", "fixed_over_spend_amount":
			value, err := nextNumber(raw)
			if err != nil || value < 0 {
				return budget, fmt.Errorf("NEXT %s must be a finite nonnegative number", key)
			}
			if key == "amount" {
				budget.Amount = value
			} else {
				budget.FixedOverspend = value
			}
		case "force_spend":
			switch strings.ToUpper(raw) {
			case "TRUE", "YES", "1":
				budget.ForceSpend = true
			case "FALSE", "NO", "0":
				budget.ForceSpend = false
			default:
				return budget, fmt.Errorf("NEXT force_spend must be TRUE, FALSE, YES, NO, 1, or 0")
			}
		default:
			return budget, fmt.Errorf("unexpected NEXT argument %q", key)
		}
	}
	if raw, ok := os.LookupEnv("OVERSPEND"); ok {
		rate, err := nextNumber(raw)
		if err != nil || rate < 0 {
			return budget, fmt.Errorf("NEXT OVERSPEND must be a finite nonnegative number")
		}
		budget.OverspendRate = rate
	}
	return budget, nil
}

func nextNumber(text string) (float64, error) {
	value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, fmt.Errorf("invalid number")
	}
	return value, nil
}

func nextTarget(cell any) (float64, error) {
	if text, ok := cell.(string); ok {
		value, err := nextNumber(strings.TrimSuffix(strings.TrimSpace(text), "%"))
		return value / 100, err
	}
	return portfolio.AllocationCellNumber(cell, false)
}

func nextTable(plan fin.NextPlan, styles theme.Styles) (string, table.Model) {
	headers := []string{"Symbol", "Price", "Expected Alloc", "Alloc Before", "Shares to Buy", "Budget Spent", "Alloc After"}
	rows := make([][]string, 0, len(plan.Rows)+1)
	number := func(value float64) string { return util.ConvertFloatToStringWithThousandsSeparator(value, false) }
	percent := func(value float64) string { return number(value*100) + "%" }
	for _, row := range plan.Rows {
		var shares, spent string
		if row.SharesToBuy > 0 {
			shares, spent = strconv.FormatInt(row.SharesToBuy, 10), "$"+number(row.BudgetSpent)
		}
		rows = append(rows, []string{row.Symbol, number(row.Price), percent(row.TargetAllocation), percent(row.AllocationBefore),
			shares, spent, percent(row.AllocationAfter)})
	}
	rows = append(rows, []string{"Total Spent", "", "", "", "", "$" + number(plan.TotalSpent)})
	return "Investment Budget: $" + number(plan.Budget), allocationTable(headers, rows, styles)
}

func allocationTable(headers []string, records [][]string, styles theme.Styles) table.Model {
	widths := make([]int, len(headers))
	rows := make([]table.Row, 0, len(records))
	for _, cells := range records {
		data := table.RowData{}
		for i, cell := range cells {
			widths[i] = max(widths[i], lipgloss.Width(cell))
			data[headers[i]] = cell
		}
		rows = append(rows, table.NewRow(data))
	}
	columns := make([]table.Column, 0, len(headers))
	for i, header := range headers {
		style := lipgloss.NewStyle().Padding(0, 1)
		if i == 0 {
			style = style.Align(lipgloss.Left)
		}
		columns = append(columns, table.NewColumn(header, header, max(widths[i], lipgloss.Width(header))+2).WithStyle(style))
	}
	return table.New(columns).WithRows(rows).WithRowBorder(true).
		WithBaseStyle(lipgloss.NewStyle().Align(lipgloss.Right).Foreground(styles.TextColor)).
		WithBorderForeground(styles.MutedColor).HeaderStyle(styles.Accent.Bold(true)).Focused(true)
}
