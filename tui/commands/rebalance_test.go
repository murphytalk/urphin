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
	mktdata "github.com/murphytalk/urphin/internal/marketdata"
	"github.com/murphytalk/urphin/internal/theme"
	"github.com/murphytalk/urphin/shared/fin"
	"github.com/murphytalk/urphin/tui/setup"
)

func TestRebalanceParseAndRegistration(t *testing.T) {
	const usage = "REBALANCE [<pct> [<fixed_over_spend_amount>]]"
	if got := Usage("REBALANCE"); got != usage {
		t.Fatalf("usage = %q, want %q", got, usage)
	}
	for _, tc := range []struct{ line, pct, fixed string }{
		{"REBALANCE", "", ""},
		{"rebalance 200", "200", ""},
		{"REBALANCE 15.5 200", "15.5", "200"},
	} {
		name, args, err := Parse(tc.line)
		if err != nil || name != "REBALANCE" || args["pct"] != tc.pct || args["fixed_over_spend_amount"] != tc.fixed {
			t.Errorf("Parse(%q) = %s, %v, %v", tc.line, name, args, err)
		}
	}
	if _, err := RunCmd(t.Context(), &setup.AppCtx{}, "REBALANCE", nil, true); err == nil || !strings.Contains(err.Error(), "requires app.google.service-account-file") {
		t.Fatalf("missing service key error = %v", err)
	}
	if _, err := RunCmd(t.Context(), &setup.AppCtx{}, "REBALANCE", map[string]string{"pct": "-1"}, true); err == nil || !strings.Contains(err.Error(), "finite nonnegative") {
		t.Fatalf("invalid percent error = %v", err)
	}
}

func TestRebalanceReportsBothStrategiesWithSharedPortfolioInputs(t *testing.T) {
	original, _ := cmdReg.Get("REBALANCE")
	t.Cleanup(func() { cmdReg.Register(original) })
	cmdReg.Register(&RebalanceCmd{readValues: func(_ context.Context, id, name string) ([][]any, error) {
		if id != "test-sheet" || name != "REBALANCE" {
			t.Fatalf("read %q, %q", id, name)
		}
		return [][]any{
			{"AAA", "5%", "70", "$1", "", "$850"},
			{"BBB", "95%", "40", "$1"},
			{"ZZZ", "0%", "0"},
		}, nil
	}})
	app := &setup.AppCtx{
		GetLastPrice: func(context.Context, []string) (map[string]float64, error) {
			return map[string]float64{"AAA": 100, "BBB": 100}, errors.New("no quote for ZZZ")
		},
		Cfg: &c.Config{App: c.AppCfg{
			Google: &c.GoogleCfg{ServiceAccountFile: "key.json", PortfolioSheetID: "test-sheet"},
		}},
		Db: &posTestBackend{positions: map[string]databackend.Position{
			"AAA": {Shares: 1.5}, "BBB": {Shares: 10},
		}},
		Styles: theme.BuildStyles(theme.Default(), ""),
	}
	output, err := RunCmd(t.Context(), app, "REBALANCE", map[string]string{"pct": "50", "fixed_over_spend_amount": "51"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var plan fin.RebalancePlan
	if err := json.Unmarshal([]byte(output), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.SellProceeds != 150 || plan.WholeBuyBudget != 201 || plan.WholeSpent != 200 || plan.FractionalSpent != 150 ||
		len(plan.Rows) != 2 || plan.Rows[0].SellShares != 1.5 || plan.Rows[1].FractionalBuyShares != 1.5 {
		t.Fatalf("unexpected JSON: %s", output)
	}
	app.GetLastPrice = nil
	// ZZZ has an unusable cached price, so the lookup subscribes and the feed
	// answers with a metadata-only quote: the row stays non-tradable.
	service := mktdata.NewMktData()
	service.RegisterMktDataFeed(c.QuoteSourceYahoo, &posZeroQuoteFeed{symbol: "ZZZ"})
	if err := service.Start(mktdata.MktDataConfig{CachePath: filepath.Join(t.TempDir(), "cache.json"), Cfg: &c.Config{App: c.AppCfg{MktDataFeed: c.QuoteSourceYahoo}}}); err != nil {
		t.Fatal(err)
	}
	defer service.Stop()
	app.MktData = &posMarketData{MktData: service, prices: map[string]float64{"AAA": 100, "BBB": 100, "ZZZ": 0}}
	result, err := RunTUI(t.Context(), app, "REBALANCE", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Whole Shares", "Fractional Shares", "SELL", "BUY", "1.5000",
		"From Sells", "Buy Budget", "Actual Spent", "ZZZ", "non-tradable"} {
		if !strings.Contains(result.Content, want) {
			t.Errorf("missing %q in TUI output:\n%s", want, result.Content)
		}
	}
}
