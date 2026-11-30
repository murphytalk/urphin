package commands_test

import (
	"reflect"
	"testing"

	"github.com/murphytalk/urphin/tui/commands"
)

func TestParsePosFilters(t *testing.T) {
	for _, test := range []struct {
		line string
		args map[string]string
	}{
		{"pos", map[string]string{}},
		{"pos " + brokerOne, map[string]string{"broker": brokerOne}},
		{"pos aapl", map[string]string{"ticker": "AAPL"}},
		{"pos " + brokerOne + " 7203.T", map[string]string{"broker": brokerOne, "ticker": "7203.T"}},
	} {
		name, args, err := commands.Parse(test.line)
		if err != nil || name != "POS" || !reflect.DeepEqual(args, test.args) {
			t.Errorf("Parse(%q) = %q, %v, %v", test.line, name, args, err)
		}
	}
	if commands.Usage("POS") == "" || commands.CmdHelp("POS") == "" {
		t.Fatal("POS help or argument hints missing")
	}
}
