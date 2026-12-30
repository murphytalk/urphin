package setup

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	c "github.com/murphytalk/urphin/internal"
)

func writeCfg(t *testing.T, body string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "urphin.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	return path
}

// TestLoadConfigParsesTaggedKeys pins the yaml tags: camelCase keys such as
// logKeepDays only match a tagged field, and a typo in either the tag or the key
// leaves the zero value behind with no error at all.
func TestLoadConfigParsesTaggedKeys(t *testing.T) {
	path := writeCfg(t, `app:
  logSize: 20
  logKeepDays: 7
  mkt-data-feed: alpaca
  mkt-feed:
    quote-queue-size: 20
postgres:
  neon: postgresql://user:pass@neon.lan/db
  router: postgresql://postgres:pass@router.lan:5432/urphin
alpaca:
  key: PKKEY
  secret: s3cret
`)

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	if want := 20; cfg.App.LogSize != want {
		t.Errorf("App.LogSize = %d, want %d", cfg.App.LogSize, want)
	}
	if cfg.App.LogKeepDays == nil || *cfg.App.LogKeepDays != 7 {
		t.Errorf("App.LogKeepDays = %v, want 7", cfg.App.LogKeepDays)
	}
	if cfg.App.MktDataFeed != "alpaca" {
		t.Errorf("App.MktDataFeed = %q, want alpaca", cfg.App.MktDataFeed)
	}
	if got := cfg.App.MktFeed.QuoteQueueSize; got != 20 {
		t.Errorf("App.MktFeed.QuoteQueueSize = %d, want 20", got)
	}
	if want := "postgresql://user:pass@neon.lan/db"; cfg.Postgres["neon"] != want {
		t.Errorf("Postgres[neon] = %q, want %q", cfg.Postgres["neon"], want)
	}
	if want := "postgresql://postgres:pass@router.lan:5432/urphin"; cfg.Postgres["router"] != want {
		t.Errorf("Postgres[router] = %q, want %q", cfg.Postgres["router"], want)
	}
	if want := "PKKEY"; cfg.Alpaca.Key != want {
		t.Errorf("Alpaca.Key = %q, want %q", cfg.Alpaca.Key, want)
	}
	if want := "s3cret"; cfg.Alpaca.Secret != want {
		t.Errorf("Alpaca.Secret = %q, want %q", cfg.Alpaca.Secret, want)
	}
}

// TestLoadConfigIgnoresUnknownKeys keeps the config forward compatible: a file
// written for a build that knows more keys must still load here.
func TestLoadConfigIgnoresUnknownKeys(t *testing.T) {
	path := writeCfg(t, `app:
  logKeepDays: 3
  futureKnob: true
postgres:
  neon: dsn
somethingElse: 123
`)

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig rejected unknown keys: %v", err)
	}
	if want := 3; cfg.App.LogKeepDays == nil || *cfg.App.LogKeepDays != want {
		t.Errorf("App.LogKeepDays = %v, want %d", cfg.App.LogKeepDays, want)
	}
}

func TestLoadConfigResolvesServiceAccountKeyWithoutReadingIt(t *testing.T) {
	dir := t.TempDir()
	configDir := filepath.Join(dir, "config")
	otherDir := filepath.Join(dir, "elsewhere")
	home := filepath.Join(dir, "home")
	for _, path := range []string{configDir, otherDir, home} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	configPath := filepath.Join(configDir, "urphin.yaml")
	if err := os.WriteFile(configPath, []byte(`app:
  google:
    service-account-file: credentials/service-account.json
    portfolio-sheet-id: abc-123
`), 0o600); err != nil {
		t.Fatal(err)
	}
	oldwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(otherDir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldwd)
	cfg, err := LoadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.App.Google == nil {
		t.Fatal("Google config is nil")
	}
	if got, want := cfg.App.Google.ServiceAccountFile, filepath.Join(configDir, "credentials/service-account.json"); got != want {
		t.Errorf("NEXT credentials path = %q, want %q", got, want)
	}
	if got, want := cfg.App.Google.PortfolioSheetID, "abc-123"; got != want {
		t.Errorf("spreadsheet ID = %q, want %q", got, want)
	}
	absolutePath := filepath.Join(dir, "absolute-credentials.json")
	for input, want := range map[string]string{
		absolutePath:     absolutePath,
		"~/service.json": filepath.Join(home, "service.json"),
	} {
		cfg, err := LoadConfig(writeCfg(t, "app:\n  google:\n    service-account-file: "+input+"\n"))
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.App.Google.ServiceAccountFile; got != want {
			t.Errorf("credentials path = %q, want %q", got, want)
		}
	}
}

// TestLoadConfigKeepDaysPresence pins the pointer: an explicit 0 (keep every
// rotated file) must stay distinguishable from a key that is not there at all,
// which falls back to the default.
func TestLoadConfigKeepDaysPresence(t *testing.T) {
	t.Run("explicit zero", func(t *testing.T) {
		cfg, err := LoadConfig(writeCfg(t, "app:\n  logKeepDays: 0\n"))
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		if cfg.App.LogKeepDays == nil {
			t.Fatal("App.LogKeepDays = nil, want pointer to 0")
		}
		if *cfg.App.LogKeepDays != 0 {
			t.Errorf("*App.LogKeepDays = %d, want 0", *cfg.App.LogKeepDays)
		}
	})

	t.Run("absent keys", func(t *testing.T) {
		cfg, err := LoadConfig(writeCfg(t, "app:\n  futureKnob: true\n"))
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		if cfg.App.LogKeepDays != nil {
			t.Errorf("App.LogKeepDays = %v, want nil for an absent key", *cfg.App.LogKeepDays)
		}
		if cfg.App.LogSize != 0 {
			t.Errorf("App.LogSize = %d, want 0 for an absent key", cfg.App.LogSize)
		}
	})
}

func TestLoadMarketMoveSettings(t *testing.T) {
	cfg, err := LoadConfig(writeCfg(t, "app:\n  market-move-value-cap-percent: 10\n  market-move-daily-cap-percent: 1\n  market-move-curve: sqrt\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.App.MarketMoveValueCapPercent == nil || *cfg.App.MarketMoveValueCapPercent != 10 || cfg.App.MarketMoveDailyCapPercent == nil || *cfg.App.MarketMoveDailyCapPercent != 1 || cfg.App.MarketMoveCurve != "sqrt" {
		t.Fatalf("market move settings = %+v", cfg.App)
	}
	cfg, err = LoadConfig(writeCfg(t, "app: {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.App.MarketMoveValueCapPercent != nil || cfg.App.MarketMoveDailyCapPercent != nil || cfg.App.MarketMoveCurve != "" {
		t.Fatalf("unexpected defaults: %+v", cfg.App)
	}
	cfg, err = LoadConfig(writeCfg(t, "app:\n  market-move-cap-percent: 7.5\n"))
	if err != nil || cfg.App.MarketMoveValueCapPercent != nil || cfg.App.MarketMoveDailyCapPercent != nil {
		t.Fatalf("removed legacy cap unexpectedly affected settings: %+v, %v", cfg.App, err)
	}
}

func TestLoadConfigRejectsInvalidMarketMoveScalars(t *testing.T) {
	for _, body := range []string{"app:\n  market-move-value-cap-percent: nope\n", "app:\n  market-move-daily-cap-percent: nope\n", "app:\n  market-move-curve: [linear]\n"} {
		if _, err := LoadConfig(writeCfg(t, body)); err == nil {
			t.Fatalf("accepted invalid market move scalar: %s", body)
		}
	}
}

func TestLoadConfigMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent.yaml")

	if _, err := LoadConfig(path); err == nil {
		t.Fatal("LoadConfig accepted a missing file")
	}
}

// TestLoadConfigReportsMalformedFile keeps the decoder error, which carries the
// line and column, instead of swallowing it.
func TestLoadConfigReportsMalformedFile(t *testing.T) {
	path := writeCfg(t, "app:\n  logKeepDays: seven\n")

	_, err := LoadConfig(path)
	if err == nil {
		t.Fatal("LoadConfig accepted a non-numeric logKeepDays")
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %q does not name the config file %q", err, path)
	}
}

func TestLoadOrCreateWritesDefaultConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "configs", "urphin.yaml")
	defaultCfg := c.Settings{
		RefreshInterval: 30,
		Sort:            "ticker",
	}

	var cfg c.Settings
	if err := LoadOrCreate(&cfg, path, func(p string) (*c.Settings, error) {
		return LoadSettings(p)
	}, &defaultCfg); err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}
	if cfg.RefreshInterval != defaultCfg.RefreshInterval || cfg.Sort != defaultCfg.Sort {
		t.Fatalf("cfg = %#v, want %#v", cfg, defaultCfg)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected config file to be created at %q: %v", path, err)
	}
	loaded, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings(%q): %v", path, err)
	}
	if loaded.RefreshInterval != defaultCfg.RefreshInterval || loaded.Sort != defaultCfg.Sort {
		t.Fatalf("loaded = %#v, want %#v", loaded, defaultCfg)
	}
}

func TestLoadSettingsDefaultsTableAlignmentToLeft(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(path, []byte("interval: 10\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	settings, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if settings.TableAlignment != "left" {
		t.Fatalf("TableAlignment = %q, want %q", settings.TableAlignment, "left")
	}
}

func TestWatchlistFiltersRoundTripAndLegacyDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.yaml")
	want := &c.Settings{WatchlistFilters: map[string]c.WatchlistFilter{
		"Growth": {Enabled: true, Tickers: []string{"AAPL", "NVDA"}},
		"Japan":  {Tickers: []string{"7203.T"}},
	}}
	if err := SaveSettings(path, want); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	got, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if !reflect.DeepEqual(got.WatchlistFilters, want.WatchlistFilters) {
		t.Fatalf("WatchlistFilters = %#v, want %#v", got.WatchlistFilters, want.WatchlistFilters)
	}
	legacy := writeCfg(t, "interval: 10\n")
	got, err = LoadSettings(legacy)
	if err != nil {
		t.Fatalf("LoadSettings legacy: %v", err)
	}
	if got.WatchlistFilters != nil {
		t.Fatalf("legacy WatchlistFilters = %#v, want nil (filter off)", got.WatchlistFilters)
	}
}

// TestLoadConfigRejectsInvalidTxMarkers keeps a malformed app.txmk from failing
// later at the first MKTX run.
func TestLoadConfigRejectsInvalidTxMarkers(t *testing.T) {
	path := writeCfg(t, `app:
  txmk:
    - prop-name: strategy
      prop-type: list
`)
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "requires prop-values") {
		t.Fatalf("LoadConfig err = %v, want txmk validation error", err)
	}

	path = writeCfg(t, `app:
  txmk:
    - prop-name: daily_buy
      prop-type: bool
`)
	cfg, err := LoadConfig(path)
	if err != nil || len(cfg.App.TxMarkers) != 1 {
		t.Fatalf("LoadConfig = %+v, err = %v, want one marker", cfg, err)
	}
}
