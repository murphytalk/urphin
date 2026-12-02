package actor

import (
	"context"
	"errors"
	"sync"

	c "github.com/murphytalk/urphin/internal"
)

// Client implements the feed operations by sending commands to a feed owner.
type Client struct {
	commands chan<- Command
	done     <-chan struct{}
	terminal *Result
	stopped  error
	stopOnce sync.Once
	stopErr  error
}

// NewClient borrows the owner's terminal result. The owner writes it before
// closing done, after all its workers have joined.
func NewClient(commands chan<- Command, done <-chan struct{}, terminal *Result, stopped error) *Client {
	return &Client{commands: commands, done: done, terminal: terminal, stopped: stopped}
}

func (m *Client) Snapshot(ctx context.Context, fresh bool) ([]c.QuoteUpdate, error) {
	kind := GetSnapshot
	if fresh {
		kind = GetFreshSnapshot
	}
	result := m.request(NewCommand(ctx, 0, kind, nil, 0))
	return result.Quotes, result.Err
}

func (m *Client) SetSymbols(ctx context.Context, symbols []string, versionVector int) error {
	command := NewCommand(ctx, 0, SetSymbols, symbols, versionVector)
	return m.request(command).Err
}

func (m *Client) SetVisibleSymbols(ctx context.Context, symbols []string) error {
	return m.request(NewCommand(ctx, 0, SetVisibleSymbols, symbols, 0)).Err
}

func (m *Client) Start(ctx context.Context) error {
	command := NewCommand(ctx, 0, Start, nil, 0)
	return m.request(command).Err
}

func (m *Client) SetQuoteUpdates(updates chan<- c.QuoteUpdate) {
	command := NewCommand(context.Background(), 0, SetQuoteUpdates, nil, 0)
	command.QuoteUpdates = updates
	_ = m.request(command)
}

func (m *Client) Stop() error {
	m.stopOnce.Do(func() {
		command := NewCommand(context.Background(), 0, Stop, nil, 0)
		err := m.request(command).Err
		<-m.done
		if !errors.Is(err, context.Canceled) {
			m.stopErr = err
		}
	})
	return m.stopErr
}

func (m *Client) request(command Command) Result {
	select {
	case <-m.done:
		return m.completedRequest(command)
	default:
	}
	select {
	case <-m.done:
		return m.completedRequest(command)
	case <-command.Context.Done():
		select {
		case result := <-command.Reply():
			return result
		default:
		}
		return Result{OperationID: command.OperationID, Kind: command.Kind, Err: command.Context.Err()}
	case m.commands <- command:
	}
	select {
	case result := <-command.Reply():
		return result
	case <-command.Context.Done():
		return Result{OperationID: command.OperationID, Kind: command.Kind, Err: command.Context.Err()}
	case <-m.done:
		return m.completedRequest(command)
	}
}

func (m *Client) completedRequest(command Command) Result {
	result := *m.terminal
	if command.Kind == Stop {
		if errors.Is(result.Err, context.Canceled) {
			result.Err = nil
		}
		return result
	}
	if result.Err == nil {
		result.Err = m.stopped
	}
	return result
}
