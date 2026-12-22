//go:build !extension

package commands

import (
	"slices"
	"testing"
)

func TestPublicHelpOmitsExtensionCommands(t *testing.T) {
	for _, name := range []string{"OPT", "OPTP", "AOTX", "ELW", "OPTCF", "INCOME", "R", "QQQ", "LEAP", "RATIO", "MTX", "NEXT", "REBALANCE"} {
		if slices.Contains(HelpCommands(), name) {
			t.Errorf("public HELP includes extension command %s", name)
		}
	}
	if !slices.Contains(HelpCommands(), "SPLIT") || CmdHelp("SPLIT") == "" {
		t.Error("public HELP omits SPLIT")
	}
}
