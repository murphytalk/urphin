package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	databackend "github.com/murphytalk/urphin/data/backend"
	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/shared/logging"
	"github.com/murphytalk/urphin/tui/setup"
	"gopkg.in/natefinch/lumberjack.v2"
)

func readLog(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("read %q: %v", name, err)
	}
	return string(data)
}

type startUITestBackend struct {
	databackend.DataBackend
	err    error
	closed bool
}

func (b *startUITestBackend) GetWatchList(context.Context, *string) ([]databackend.Watchlist, error) {
	return nil, b.err
}

func (*startUITestBackend) GetAssetsWithPositions(context.Context, *string, []c.AssetClass) ([]string, error) {
	return nil, nil
}

func (b *startUITestBackend) Close(context.Context) error {
	b.closed = true
	return nil
}

func TestStartUIPropagatesValidationErrorsWithoutClosingBackend(t *testing.T) {
	oldCtx := ctx
	t.Cleanup(func() { ctx = oldCtx })
	sentinel := errors.New("watchlist read failed")
	for _, tc := range []struct {
		name string
		app  setup.AppCtx
		want string
		wrap bool
	}{
		{"missing backend", setup.AppCtx{Settings: &c.Settings{}}, "data backend and settings", false},
		{"missing settings", setup.AppCtx{Db: &startUITestBackend{}}, "data backend and settings", false},
		{"backend failure", setup.AppCtx{Db: &startUITestBackend{err: sentinel}, Settings: &c.Settings{}}, "load watchlists", true},
		{"missing feed", setup.AppCtx{Db: &startUITestBackend{}, Settings: &c.Settings{}}, "UI requires market data", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx = tc.app
			err := startUI(context.Background(), nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) || (tc.wrap && !errors.Is(err, sentinel)) {
				t.Fatalf("startUI error %v, want %q (wrapped=%t)", err, tc.want, tc.wrap)
			}
			if b, ok := ctx.Db.(*startUITestBackend); ok && b.closed {
				t.Fatal("startUI closed the application-owned backend on failure")
			}
		})
	}
}

func TestResolveOneShotMktDataFeed(t *testing.T) {
	oldCfg := ctx.Cfg
	ctx.Cfg = &c.Config{}
	t.Cleanup(func() { ctx.Cfg = oldCfg })

	for _, test := range []struct {
		input    c.QuoteSource
		override string
		want     bool
		wantErr  bool
	}{
		{input: "", want: true},
		{input: "yahoo", want: true},
		{input: "alpaca", want: true},
		{input: "yahoo", override: "alpaca", want: true},
		{input: "alpaca", override: "yahoo", want: true},
		{input: "", override: "Yahoo", wantErr: true},
		{input: "Yahoo", wantErr: true},
		{input: "other", wantErr: true},
	} {
		t.Run(string(test.input)+"/"+test.override, func(t *testing.T) {
			// Feed validation is lazy: it must only fail when a command actually requests prices.
			getLastPrices := resolveOneShotMktDataFeed(test.input, test.override, c.KeySecretCfg{}, "")
			if getLastPrices == nil {
				t.Fatal("resolveOneShotMktDataFeed returned nil function")
			}
			selected := string(test.input)
			if test.override != "" {
				selected = test.override
			}
			_, err := getLastPrices(context.Background(), nil)
			if (err != nil) != test.wantErr {
				t.Fatalf("one-shot resolver(%q, %q) error = %v, wantErr %v", test.input, test.override, err, test.wantErr)
			}
			if !test.wantErr && (selected == "" || selected == "yahoo") {
				prices, err := getLastPrices(context.Background(), nil)
				if err != nil || len(prices) != 0 {
					t.Errorf("Yahoo last-price function returned %v, %v; want empty prices and no error", prices, err)
				}
			}
		})
	}
}

// TestConfigLoadFailureLogsError pins the ordering: logging is configured
// before the config path is validated, so the rejection is written in the
// normal record format instead of the default handler's one.
func TestConfigLoadFailureLogsError(t *testing.T) {
	dir := t.TempDir()

	oldCfgPath, oldLogPath, oldCfg, oldDefault := cfgPath, logPath, ctx.Cfg, slog.Default()
	t.Cleanup(func() {
		closeLogging()
		cfgPath, logPath, ctx.Cfg = oldCfgPath, oldLogPath, oldCfg
		slog.SetDefault(oldDefault)
	})

	ctx.Cfg = nil
	cfgPath = filepath.Join(dir, "missing.yaml")
	logPath = filepath.Join(dir, "urphin.log")

	// Load config (fails) then setup logging - same order as main
	cfgErr := loadCfg()
	if err := setupLogging(); err != nil {
		closeLogging()
		t.Fatalf("setupLogging failed: %v", err)
	}
	if cfgErr == nil {
		t.Fatal("loadCfg accepted a missing config file")
	}
	// main logs the returned error before closing the log file; mirror that.
	slog.Error("urphin failed", "error", cfgErr)
	closeLogging()

	pattern := regexp.MustCompile(`^time=\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}(Z|[+-]\d{2}:\d{2}) level=ERROR msg="urphin failed" trace=[0-9a-f]{8} error="config file .* does not exist"\n$`)
	if data := readLog(t, logPath); !pattern.MatchString(data) {
		t.Fatalf("log record = %q, want match for %s", data, pattern)
	}
}

// TestSetupLoggingRejectsUnwritablePath guards the setup error path: a log path
// below a regular file cannot be created and must be reported, not silently
// downgraded to the default handler.
func TestSetupLoggingRejectsUnwritablePath(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatalf("prepare blocker: %v", err)
	}

	oldLog, oldLogs := logPath, logs
	t.Cleanup(func() { logPath, logs = oldLog, oldLogs })

	logPath = filepath.Join(blocker, "urphin.log")
	if err := setupLogging(); err == nil {
		closeLogging()
		t.Fatal("setupLogging accepted a path below a regular file")
	}
}

// TestLogSettings pins how the rotation settings resolve from the config, now
// that no flag overrides them: a configured value wins, an absent one falls back
// to the defaults, and a configured 0 keepDays keeps every rotated file.
func TestLogSettings(t *testing.T) {
	days := func(v int) *int { return &v }

	for _, tc := range []struct {
		name     string
		cfg      *c.Config
		wantSize int
		wantKeep int
	}{
		{name: "no config", wantSize: logging.DefaultMaxSize, wantKeep: 7},
		{name: "configured", cfg: &c.Config{App: c.AppCfg{LogSize: 20, LogKeepDays: days(30)}}, wantSize: 20, wantKeep: 30},
		{name: "keep 0 keeps all", cfg: &c.Config{App: c.AppCfg{LogSize: 20, LogKeepDays: days(0)}}, wantSize: 20, wantKeep: 0},
		{name: "absent keys use defaults", cfg: &c.Config{}, wantSize: logging.DefaultMaxSize, wantKeep: 7},
		{name: "zero size uses default", cfg: &c.Config{App: c.AppCfg{LogSize: 0, LogKeepDays: days(3)}}, wantSize: logging.DefaultMaxSize, wantKeep: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			size, keep := logSettings(tc.cfg)
			if size != tc.wantSize || keep != tc.wantKeep {
				t.Errorf("logSettings(%#v) = (%d, %d), want (%d, %d)", tc.cfg, size, keep, tc.wantSize, tc.wantKeep)
			}
		})
	}
}

// TestConfigSetsRotationFromConfig pins the whole path end to end: the file
// must be read before logging is configured, so app.logSize and app.logKeepDays
// reach lumberjack's MaxSize and MaxAge.
func TestConfigSetsRotationFromConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "urphin.yaml")
	body := "app:\n  logSize: 20\n  logKeepDays: 30\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	oldCfg, oldCfgPath, oldLog, oldLogs, oldDefault := ctx.Cfg, cfgPath, logPath, logs, slog.Default()
	t.Cleanup(func() {
		closeLogging()
		ctx.Cfg, cfgPath, logPath, logs = oldCfg, oldCfgPath, oldLog, oldLogs
		slog.SetDefault(oldDefault)
	})

	ctx.Cfg, logs = nil, nil
	cfgPath = path
	logPath = filepath.Join(dir, "urphin.log")

	// Simulate main: load config then setup logging
	if err := loadCfg(); err != nil {
		t.Fatalf("loadCfg: %v", err)
	}
	if err := setupLogging(); err != nil {
		t.Fatalf("setupLogging: %v", err)
	}

	closer, ok := logs.(*lumberjack.Logger)
	if !ok {
		closeLogging()
		t.Fatalf("closer = %T, want *lumberjack.Logger", logs)
	}
	if closer.MaxSize != 20 || closer.MaxAge != 30 {
		t.Errorf("lumberjack MaxSize, MaxAge = %d, %d, want 20, 30", closer.MaxSize, closer.MaxAge)
	}
}
