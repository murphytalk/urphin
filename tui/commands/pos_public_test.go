//go:build !extension

package commands

import "testing"

func TestPublicPosHasNoOtherProfitImplementation(t *testing.T) {
	command, ok := cmdReg.Get("POS")
	if !ok {
		t.Fatal("public POS is not registered")
	}
	pos, ok := command.(*PosCmd)
	if !ok || pos.LoadOtherProfit != nil {
		t.Fatal("public POS must not install an extra-profit provider")
	}
}
