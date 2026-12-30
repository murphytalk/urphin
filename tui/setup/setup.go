package setup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/goccy/go-yaml"
	databackend "github.com/murphytalk/urphin/data/backend"
	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/marketdata"
	"github.com/murphytalk/urphin/internal/theme"
	"github.com/murphytalk/urphin/tui/dashboard"
)

type AppCtx struct {
	Cfg                *c.Config               // loaded from --config, app only reads it
	Settings           *c.Settings             // loaded from settings.yaml, app updates it with lastest settings
	Debug              bool                    // set by --debug-log, app only reads it
	Styles             theme.Styles            // resolved once during application startup
	Db                 databackend.DataBackend // initialized in setup, used by app
	Watchlists         []databackend.Watchlist
	MktData            mktdata.MktData
	GetLastPrice       func(context.Context, []string) (map[string]float64, error)
	OnMarketDataUpdate func()
	Dashboard          *dashboard.Service
}

// LoadConfig reads the YAML file at path into a Config.
//
// The tags are load-bearing: without them the decoder matches the lowercased Go
// field name against the key, so camelCase keys such as logKeepDays fail to
// match and the field silently keeps its zero value.
//
// Unknown keys are ignored on purpose, so a file shared with a build that knows
// more keys still loads.
func loadConfig[T any](path string) (*T, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var cfg T
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}

	return &cfg, nil
}

func LoadConfig(path string) (*c.Config, error) {
	cfg, err := loadConfig[c.Config](path)
	if err != nil {
		return nil, err
	}
	if err := cfg.App.ValidateTxMarkers(); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if google := cfg.App.Google; google != nil && google.ServiceAccountFile != "" {
		resolved, err := resolveConfigPath(path, google.ServiceAccountFile)
		if err != nil {
			return nil, fmt.Errorf("resolve Google Sheets credential path: %w", err)
		}
		google.ServiceAccountFile = resolved
	}
	return cfg, nil
}

func resolveConfigPath(configPath, path string) (string, error) {
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, path[2:])
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	return filepath.Abs(filepath.Join(filepath.Dir(configPath), path))
}

func LoadSettings(path string) (*c.Settings, error) {
	settings := &c.Settings{FollowWatchlist: true, TableAlignment: "left"}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(data, settings); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if settings.TableAlignment == "" {
		settings.TableAlignment = "left"
	}
	return settings, nil
}

func saveConfig[T any](path string, cfg *T) error {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal config for %q: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config directory for %q: %w", path, err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write config %q: %w", path, err)
	}
	return nil
}

func SaveSettings(path string, settings *c.Settings) error {
	return saveConfig(path, settings)
}

func LoadOrCreate[T any](cfg *T, path string, load func(string) (*T, error), defaultValue *T) error {
	info, err := os.Stat(path)
	if err != nil {
		if defaultValue == nil {
			if errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("config file %q does not exist", path)
			}
			return fmt.Errorf("cannot access config file %q: %w", path, err)
		}

		*cfg = *defaultValue
		return saveConfig(path, defaultValue)
	}
	if info.IsDir() {
		return fmt.Errorf("config path %q is a directory, not a file", path)
	}

	loaded, err := load(path)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	*cfg = *loaded

	return nil
}
