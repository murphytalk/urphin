package portfolio

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"unicode"

	backend "github.com/murphytalk/urphin/data/backend"
	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/shared/gsheet"
)

type AllocationSheetReader func(context.Context, string, string) ([][]any, error)

type AllocationRow struct {
	Symbol string
	Number int
	cells  []any
}

func ReadAllocationRows(ctx context.Context, cfg *c.GoogleCfg, readValues AllocationSheetReader, visit func(AllocationRow) error) error {
	if cfg == nil || cfg.ServiceAccountFile == "" {
		return fmt.Errorf("requires app.google.service-account-file")
	}
	if cfg.PortfolioSheetID == "" {
		return fmt.Errorf("requires app.google.portfolio-sheet-id")
	}
	if readValues == nil {
		readValues = gsheet.NewReader(cfg.ServiceAccountFile).ReadValues
	}
	values, err := readValues(ctx, cfg.PortfolioSheetID, "REBALANCE")
	if err != nil {
		return fmt.Errorf("read REBALANCE: %w", err)
	}
	seen := make(map[string]bool, len(values))
	for i, cells := range values {
		if err := ctx.Err(); err != nil {
			return err
		}
		row := AllocationRow{Number: i + 1, cells: cells}
		first := row.Cell(0)
		symbol, ok := first.(string)
		if first == nil || (ok && strings.TrimSpace(symbol) == "") {
			continue
		}
		if !ok || strings.TrimSpace(symbol) != symbol || strings.ContainsFunc(symbol, unicode.IsControl) || seen[symbol] {
			return fmt.Errorf("invalid or duplicate symbol in REBALANCE row %d", row.Number)
		}
		seen[symbol] = true
		row.Symbol = symbol
		if err := visit(row); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (row AllocationRow) Cell(index int) any {
	if index < len(row.cells) {
		return row.cells[index]
	}
	return nil
}

func (row AllocationRow) AdditionalValue() (float64, error) {
	value, err := AllocationCellNumber(row.Cell(5), true)
	if err != nil {
		return 0, fmt.Errorf("invalid additional value in REBALANCE row %d", row.Number)
	}
	return value, nil
}

func (row AllocationRow) Position(ctx context.Context, db backend.DataBackend) (backend.Position, error) {
	if db == nil {
		return backend.Position{}, fmt.Errorf("data backend is not configured")
	}
	position, err := db.CalculatePositionAndVWAP(ctx, nil, row.Symbol)
	if err == nil {
		return position.Pos, nil
	}
	if ctx.Err() != nil {
		return backend.Position{}, ctx.Err()
	}
	shares, err := AllocationCellNumber(row.Cell(2), false)
	if err != nil {
		return backend.Position{}, fmt.Errorf("backend holdings unavailable and invalid sheet shares in REBALANCE row %d", row.Number)
	}
	slog.Warn("Used sheet shares after position lookup failed", "symbol", row.Symbol)
	return backend.Position{Sym: row.Symbol, Shares: shares}, nil
}

var allocationCurrencyFormatting = strings.NewReplacer(",", "", "$", "")

func AllocationCellNumber(cell any, optional bool) (float64, error) {
	switch value := cell.(type) {
	case float64:
		return value, nil
	case string:
		if strings.TrimSpace(value) != "" {
			value := strings.TrimSpace(allocationCurrencyFormatting.Replace(value))
			number, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
				return 0, fmt.Errorf("invalid number")
			}
			return number, nil
		}
	case nil:
	default:
		return 0, fmt.Errorf("invalid number cell")
	}
	if optional {
		return 0, nil
	}
	return 0, fmt.Errorf("missing number")
}
