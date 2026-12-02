package actor

import (
	"context"
	"testing"

	c "github.com/murphytalk/urphin/internal"
)

func TestCommandClonesInputsAndReturnsIdentifiedResult(t *testing.T) {
	symbols := []string{"AAPL", "MSFT"}
	command := NewCommand(context.Background(), 17, SetSymbols, symbols, 4)
	symbols[0] = "CHANGED"
	if command.Symbols[0] != "AAPL" {
		t.Fatal("command retained caller-owned symbol slice")
	}
	if !command.Complete(Result{Generation: 4}) {
		t.Fatal("command did not complete")
	}
	result := <-command.Reply()
	if result.OperationID != 17 || result.Kind != SetSymbols || result.Generation != 4 {
		t.Fatalf("result = %+v", result)
	}
}

func TestCompletionCannotBlockOrOutliveCancellation(t *testing.T) {
	command := NewCommand(context.Background(), 1, Stop, nil, 0)
	if !command.Complete(Result{}) || command.Complete(Result{}) {
		t.Fatal("abandoned caller blocked completion or accepted a duplicate reply")
	}
	ctx, cancel := context.WithCancel(context.Background())
	canceled := NewCommand(ctx, 2, GetSnapshot, nil, 9)
	cancel()
	if canceled.Complete(Result{Quotes: []c.QuoteUpdate{c.NewQuoteUpdate(c.AssetQuote{Symbol: "AAPL"}, 9, 1)}}) {
		t.Fatal("canceled caller received late completion")
	}
}

func TestClientCancellationWhileOwnerHoldsCommand(t *testing.T) {
	commands := make(chan Command)
	client := NewClient(commands, make(chan struct{}), &Result{}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- client.SetSymbols(ctx, []string{"AAPL"}, 3) }()
	command := <-commands
	cancel()
	if err := <-finished; err != context.Canceled {
		t.Fatalf("SetSymbols returned %v, want context.Canceled", err)
	}
	if command.Complete(Result{}) {
		t.Fatal("owner completed a canceled command")
	}
}
