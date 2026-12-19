package commands

import (
	"context"

	"github.com/murphytalk/urphin/tui/commands/registry"
)

type Command = registry.Command

// GetLastPrice resolves one-shot prices for CLI commands; set on setup.AppCtx.
type GetLastPrice = func(context.Context, []string) (map[string]float64, error)
