package alpaca

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/alpacahq/alpaca-trade-api-go/v3/marketdata"
	"github.com/alpacahq/alpaca-trade-api-go/v3/marketdata/stream"
	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/marketdata/mktfeed"
	"github.com/murphytalk/urphin/internal/marketdata/mktfeed/actor"
	"github.com/murphytalk/urphin/shared/streaming"
)

const (
	ReconnectLimit    = 20
	ReconnectDelay    = 150 * time.Millisecond
	commandBufferSize = 32
	eventBufferSize   = 256
	workerBufferSize  = 32
)

var errFeedStopped = errors.New("Alpaca market data feed stopped")

type streamClient interface {
	Connect(context.Context) error
	SubscribeToQuotes(func(stream.Quote), ...string) error
	UnsubscribeFromQuotes(...string) error
	Terminated() <-chan error
}

type streamCallbacks struct {
	quote        func(stream.Quote)
	connected    func()
	disconnected func()
}

type streamClientFactory func([]string, streamCallbacks) streamClient

type Config struct {
	Ctx                  context.Context
	Credentials          c.KeySecretCfg
	ChanError            chan error
	ChanUpdateAssetQuote chan c.QuoteUpdate

	snapshotClient      snapshotClient
	streamClientFactory streamClientFactory
}

type quoteEntry struct {
	quote     c.AssetQuote
	timestamp time.Time
	live      bool
}

// MktDataFeed exposes compatibility methods over one owner goroutine.
type MktDataFeed struct {
	*actor.Client
	ctx                 context.Context
	cancel              context.CancelFunc
	snapshotClient      snapshotClient
	streamClientFactory streamClientFactory
	chanError           chan error
	// outbound coalesces quote bursts per symbol toward Service.chanQuotes so
	// a market-open burst overwrites stale ticks for the same symbol instead
	// of dropping other symbols (E2).
	outbound *mktfeed.CoalescingQueue[string, c.QuoteUpdate]

	commands     chan actor.Command
	events       chan feedEvent
	snapshotJobs chan snapshotJob
	streamJobs   chan streamJob
	done         chan struct{}
	terminal     actor.Result
	streamed     mktfeed.StreamTracker
}

func (m *MktDataFeed) SupportsCurrency(currency string) bool { return currency == "USD" }
func (*MktDataFeed) SupportFx() bool                         { return false }
func (*MktDataFeed) SupportIndex() bool                      { return false }

// StreamingSymbols returns the last server-acknowledged active stream set.
// nil means no stream reconcile has reported yet; a non-nil empty slice means
// no symbols are actively streamed.
func (m *MktDataFeed) StreamingSymbols() []string { return m.streamed.StreamingSymbols() }

// SetCoverageChanged registers a callback invoked when active stream
// membership changes so the service wakes even when chanError is full.
func (m *MktDataFeed) SetCoverageChanged(notify func()) { m.streamed.SetCoverageChanged(notify) }

func (m *MktDataFeed) publishStreamed(symbols []string) { m.streamed.Publish(symbols) }

var _ mktfeed.MktDataFeed = (*MktDataFeed)(nil)
var _ mktfeed.VisibilityFeed = (*MktDataFeed)(nil)
var _ mktfeed.StreamSymbols = (*MktDataFeed)(nil)
var _ mktfeed.StreamCoverageNotifier = (*MktDataFeed)(nil)

func NewMktDataFeed(config Config) (*MktDataFeed, error) {
	if config.Credentials.Key == "" || config.Credentials.Secret == "" {
		return nil, errors.New("Alpaca API key and secret are required")
	}
	ctx := config.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	snapshotter := config.snapshotClient
	if snapshotter == nil {
		snapshotter = alpacaSnapshotClient{credentials: config.Credentials}
	}
	streamFactory := config.streamClientFactory
	if streamFactory == nil {
		streamFactory = newStreamClient(config.Credentials)
	}
	feed := &MktDataFeed{
		ctx:                 ctx,
		cancel:              cancel,
		snapshotClient:      snapshotter,
		streamClientFactory: streamFactory,
		chanError:           config.ChanError,
		outbound:            mktfeed.NewCoalescingQueue[string, c.QuoteUpdate](config.ChanUpdateAssetQuote, nil),
		commands:            make(chan actor.Command, commandBufferSize),
		events:              make(chan feedEvent, eventBufferSize),
		snapshotJobs:        make(chan snapshotJob, workerBufferSize),
		streamJobs:          make(chan streamJob, 1),
		done:                make(chan struct{}),
	}
	feed.Client = actor.NewClient(feed.commands, feed.done, &feed.terminal, errFeedStopped)
	go feed.run()
	return feed, nil
}

func newStreamClient(credentials c.KeySecretCfg) streamClientFactory {
	return func(initialSymbols []string, callbacks streamCallbacks) streamClient {
		return stream.NewStocksClient(
			marketdata.IEX,
			stream.WithCredentials(credentials.Key, credentials.Secret),
			stream.WithReconnectSettings(ReconnectLimit, ReconnectDelay),
			stream.WithQuotes(callbacks.quote, initialSymbols...),
			stream.WithConnectCallback(callbacks.connected),
			stream.WithDisconnectCallback(callbacks.disconnected),
		)
	}
}

type feedLifecycle uint8

const (
	feedNew feedLifecycle = iota
	feedStarting
	// feedConnected means the stream worker holds a live client, but Start has
	// not yet completed successfully (post-connect cancel or reconcile error).
	// Subsequent SetSymbols calls reconcile the live stream and Start retries
	// re-reconcile instead of failing with "already started".
	feedConnected
	feedStarted
	feedTerminal
)

type mutationKind uint8

const (
	mutationStart mutationKind = iota
	mutationSetSymbols
	mutationVisibility
)

type mutationStage uint8

const (
	mutationSnapshot mutationStage = iota
	mutationConnect
	mutationReconcile
)

type feedMutation struct {
	command     actor.Command
	operationID uint64
	kind        mutationKind
	stage       mutationStage
	symbols     []string
	visible     []string
	version     int
	snapshot    map[string]quoteEntry
}

type feedOwner struct {
	feed            *MktDataFeed
	lifecycle       feedLifecycle
	streamConnected bool
	symbols         []string
	visible         []string
	quotes          map[string]quoteEntry
	version         int
	generation      uint64
	nextID          uint64
	active          *feedMutation
	queued          []*feedMutation
	fresh           map[uint64]actor.Command
	// streamable holds symbols Alpaca could snapshot. Only they join the
	// stream subscription, so one unsupported or unquoted ticker cannot
	// block the whole batch (P2); the rest stay logical for Yahoo fallback.
	streamable map[string]struct{}
}

type snapshotJob struct {
	operationID uint64
	generation  uint64
	ctx         context.Context
	cancel      context.CancelFunc
	symbols     []string
}

type streamJobKind uint8

const (
	streamConnect streamJobKind = iota
	streamReconcile
)

type streamJob struct {
	ctx         context.Context
	visible     []string
	operationID uint64
	kind        streamJobKind
	symbols     []string
}

type feedEventKind uint8

const (
	eventSnapshot feedEventKind = iota
	eventStreamResult
	eventQuote
	eventConnected
	eventDisconnected
	eventStreamTerminated
)

type feedEvent struct {
	kind        feedEventKind
	operationID uint64
	generation  uint64
	streamKind  streamJobKind
	quote       stream.Quote
	entries     map[string]quoteEntry
	// applied is the server-acknowledged subscription set after a stream
	// reconcile; nil when the worker did not touch the live stream (C6).
	applied []string
	err     error
}

func combineContexts(parent, operation context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(operation, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func (m *MktDataFeed) run() {
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		m.runSnapshotWorker()
	}()
	go func() {
		defer workers.Done()
		m.runStreamWorker()
	}()

	owner := feedOwner{
		feed:       m,
		quotes:     make(map[string]quoteEntry),
		fresh:      make(map[uint64]actor.Command),
		streamable: make(map[string]struct{}),
	}
	terminal, stopCommands, pendingCommands := owner.loop()
	m.publishStreamed([]string{})
	m.cancel()
	m.outbound.Close()
	workersDone := make(chan struct{})
	go func() {
		workers.Wait()
		close(workersDone)
	}()

	stopError := terminal.Err
	if stopError == nil {
		stopError = errFeedStopped
	}
	for {
		select {
		case command := <-m.commands:
			if command.Kind == actor.Stop {
				stopCommands = append(stopCommands, command)
			} else {
				command.Complete(actor.Result{Err: stopError})
			}
		case <-workersDone:
			goto joined
		}
	}

joined:
	for _, command := range pendingCommands {
		command.Complete(actor.Result{Generation: terminal.Generation, Err: stopError})
	}
	for _, command := range stopCommands {
		command.Complete(actor.Result{Generation: terminal.Generation, Err: terminal.Err})
	}
	m.terminal = terminal
	close(m.done)
}

func (m *MktDataFeed) runSnapshotWorker() {
	for {
		select {
		case <-m.ctx.Done():
			return
		case job := <-m.snapshotJobs:
			started := time.Now()
			slog.Debug("Requesting Alpaca quote snapshots", "operation_id", job.operationID, "generation", job.generation, "symbol_count", len(job.symbols), "symbols", job.symbols)
			entries, missing, err := getQuoteEntries(job.ctx, m.snapshotClient, job.symbols)
			job.cancel()
			slog.Debug("Alpaca quote snapshot request completed", "operation_id", job.operationID, "generation", job.generation, "duration", time.Since(started), "snapshot_count", len(entries), "missing_count", len(missing), "error", err)
			select {
			case m.events <- feedEvent{kind: eventSnapshot, operationID: job.operationID, generation: job.generation, entries: entries, err: err}:
			case <-m.ctx.Done():
				return
			}
		}
	}
}

func (m *MktDataFeed) runStreamWorker() {
	var client streamClient
	var callbacks streamCallbacks
	var subscriptions *streaming.Subscriptions
	for {
		if client != nil {
			select {
			case <-m.ctx.Done():
				return
			case err, ok := <-client.Terminated():
				if m.ctx.Err() != nil {
					return
				}
				if !ok || err == nil {
					err = errors.New("Alpaca quote stream terminated")
				}
				select {
				case m.events <- feedEvent{kind: eventStreamTerminated, err: err}:
				case <-m.ctx.Done():
				}
				return
			case job := <-m.streamJobs:
				if job.kind == streamConnect {
					m.sendStreamResult(job, nil, nil)
				} else {
					started := time.Now()
					slog.Debug("Reconciling Alpaca quote stream subscriptions", "operation_id", job.operationID, "symbol_count", len(job.symbols), "symbols", job.symbols)
					err := subscriptions.Reconcile(job.ctx, job.symbols, job.visible)
					slog.Debug("Alpaca quote stream subscription reconciliation completed", "operation_id", job.operationID, "duration", time.Since(started), "error", err)
					m.sendStreamResult(job, err, subscriptions.Applied())
				}
			}
			continue
		}

		select {
		case <-m.ctx.Done():
			return
		case job := <-m.streamJobs:
			if job.kind != streamConnect {
				m.sendStreamResult(job, errors.New("Alpaca quote stream is not connected"), nil)
				continue
			}
			callbacks = streamCallbacks{
				quote: func(quote stream.Quote) {
					m.emitCallback(feedEvent{kind: eventQuote, quote: quote})
				},
				connected: func() {
					m.emitCallback(feedEvent{kind: eventConnected})
				},
				disconnected: func() {
					m.emitCallback(feedEvent{kind: eventDisconnected})
				},
			}
			client = m.streamClientFactory(nil, callbacks)
			started := time.Now()
			slog.Debug("Connecting Alpaca quote stream", "operation_id", job.operationID)
			err := client.Connect(m.ctx)
			slog.Debug("Alpaca quote stream connection completed", "operation_id", job.operationID, "duration", time.Since(started), "symbol_count", len(job.symbols), "error", err)
			if err != nil {
				client = nil
				m.sendStreamResult(job, err, nil)
				continue
			}
			subscriptions = streaming.New("alpaca", streaming.Operations{
				Subscribe: func(ctx context.Context, symbols []string) error {
					return client.SubscribeToQuotes(callbacks.quote, symbols...)
				},
				Unsubscribe: func(ctx context.Context, symbols []string) error { return client.UnsubscribeFromQuotes(symbols...) },
				IsLimit:     func(err error) bool { return errors.Is(err, stream.ErrSymbolLimitExceeded) },
			})
			m.sendStreamResult(job, nil, nil)
		}
	}
}

func (m *MktDataFeed) sendStreamResult(job streamJob, err error, applied []string) {
	select {
	case m.events <- feedEvent{kind: eventStreamResult, operationID: job.operationID, streamKind: job.kind, applied: applied, err: err}:
	case <-m.ctx.Done():
	}
}

func (m *MktDataFeed) emitCallback(event feedEvent) {
	select {
	case m.events <- event:
	case <-m.ctx.Done():
	default:
	}
}

func (o *feedOwner) loop() (actor.Result, []actor.Command, []actor.Command) {
	for {
		if err := o.feed.ctx.Err(); err != nil {
			return actor.Result{Kind: actor.Stop, Generation: o.version, Err: err}, nil, o.pendingCommands(err)
		}
		o.startNextMutation()
		select {
		case <-o.feed.ctx.Done():
			err := o.feed.ctx.Err()
			return actor.Result{Kind: actor.Stop, Generation: o.version, Err: err}, nil, o.pendingCommands(err)
		case command := <-o.feed.commands:
			if command.Kind == actor.Stop {
				return actor.Result{Kind: actor.Stop, Generation: o.version}, []actor.Command{command}, o.pendingCommands(errFeedStopped)
			}
			o.handleCommand(command)
		case event := <-o.feed.events:
			if terminal := o.handleEvent(event); terminal != nil {
				return *terminal, nil, o.pendingCommands(terminal.Err)
			}
		}
	}
}

func (o *feedOwner) pendingCommands(err error) []actor.Command {
	commands := make([]actor.Command, 0, len(o.fresh)+len(o.queued)+1)
	for _, command := range o.fresh {
		commands = append(commands, command)
	}
	o.fresh = make(map[uint64]actor.Command)
	if o.active != nil {
		commands = append(commands, o.active.command)
		o.active = nil
	}
	for _, mutation := range o.queued {
		commands = append(commands, mutation.command)
	}
	o.queued = nil
	for _, command := range commands {
		command.Complete(actor.Result{Generation: o.version, Err: err})
	}
	return nil
}

func (o *feedOwner) handleCommand(command actor.Command) {
	if command.Context == nil {
		command.Context = o.feed.ctx
	}
	o.nextID++
	if command.OperationID == 0 {
		command.OperationID = o.nextID
	}
	if command.Kind != actor.Stop && command.Context.Err() != nil {
		command.Complete(actor.Result{Generation: o.version, Err: command.Context.Err()})
		return
	}
	if o.lifecycle == feedTerminal {
		command.Complete(actor.Result{Generation: o.version, Err: errFeedStopped})
		return
	}
	switch command.Kind {
	case actor.Start:
		if o.lifecycle == feedStarted {
			command.Complete(actor.Result{Generation: o.version, Err: errors.New("Alpaca market data feed already started")})
			return
		}
		if len(o.queued) >= commandBufferSize {
			command.Complete(actor.Result{Generation: o.version, Err: errors.New("too many pending Alpaca feed commands")})
			return
		}
		o.queued = append(o.queued, &feedMutation{command: command, operationID: o.nextID, kind: mutationStart})
	case actor.SetVisibleSymbols:
		if len(o.queued) >= commandBufferSize {
			command.Complete(actor.Result{Err: errors.New("too many pending Alpaca feed commands")})
			return
		}
		o.queued = append(o.queued, &feedMutation{command: command, operationID: o.nextID, kind: mutationVisibility})
	case actor.SetSymbols:
		if len(o.queued) >= commandBufferSize {
			command.Complete(actor.Result{Generation: o.version, Err: errors.New("too many pending Alpaca feed commands")})
			return
		}
		o.queued = append(o.queued, &feedMutation{
			command: command, operationID: o.nextID, kind: mutationSetSymbols,
			symbols: uniqueSymbols(command.Symbols), version: command.Generation,
		})
	case actor.GetSnapshot:
		command.Complete(actor.Result{Generation: o.version, Quotes: o.snapshotQuotes()})
	case actor.SetQuoteUpdates:
		o.feed.outbound.SetOutput(command.QuoteUpdates)
		command.Complete(actor.Result{Generation: o.version})
	case actor.GetFreshSnapshot:
		o.requestFreshSnapshot(command)
	default:
		command.Complete(actor.Result{Generation: o.version, Err: fmt.Errorf("unknown Alpaca feed command %d", command.Kind)})
	}
}

func (o *feedOwner) startNextMutation() {
	if o.active != nil || len(o.queued) == 0 {
		return
	}
	o.active = o.queued[0]
	o.queued = o.queued[1:]
	mutation := o.active
	if err := mutation.command.Context.Err(); err != nil {
		o.finishMutation(err)
		return
	}
	mutation.visible = slices.Clone(o.visible)
	if mutation.kind == mutationVisibility {
		mutation.visible = slices.Clone(mutation.command.Symbols)
		mutation.symbols = slices.Clone(o.symbols)
		mutation.version = o.version
		if o.lifecycle == feedNew {
			o.visible = slices.Clone(mutation.visible)
			o.finishMutation(nil)
			return
		}
		o.beginSubscriptionChanges(mutation)
		return
	}
	if mutation.kind == mutationStart {
		if o.lifecycle != feedNew && o.lifecycle != feedConnected {
			o.finishMutation(errors.New("Alpaca market data feed already started"))
			return
		}
		wasConnected := o.lifecycle == feedConnected
		o.lifecycle = feedStarting
		mutation.symbols = slices.Clone(o.symbols)
		mutation.version = o.version
		if wasConnected {
			o.beginSubscriptionChanges(mutation)
			return
		}
	} else if o.lifecycle != feedStarted && o.lifecycle != feedNew && o.lifecycle != feedConnected {
		o.finishMutation(errors.New("Alpaca market data feed is not available"))
		return
	}
	mutation.stage = mutationSnapshot
	var snapshotSymbols []string
	if mutation.kind == mutationStart || o.lifecycle == feedNew {
		snapshotSymbols = slices.Clone(mutation.symbols)
	} else {
		snapshotSymbols = difference(mutation.symbols, o.symbols)
	}
	o.requestMutationSnapshot(mutation, snapshotSymbols)
}

func (o *feedOwner) requestMutationSnapshot(mutation *feedMutation, symbols []string) {
	if len(symbols) == 0 {
		o.handleSnapshot(feedEvent{kind: eventSnapshot, operationID: mutation.operationID, generation: o.generation, entries: map[string]quoteEntry{}})
		return
	}
	ctx, cancel := combineContexts(o.feed.ctx, mutation.command.Context)
	job := snapshotJob{operationID: mutation.operationID, generation: o.generation, ctx: ctx, cancel: cancel, symbols: slices.Clone(symbols)}
	select {
	case o.feed.snapshotJobs <- job:
	default:
		cancel()
		o.finishMutation(errors.New("Alpaca snapshot worker is busy"))
	}
}

func (o *feedOwner) requestFreshSnapshot(command actor.Command) {
	if o.lifecycle == feedTerminal {
		command.Complete(actor.Result{Generation: o.version, Err: errFeedStopped})
		return
	}
	o.nextID++
	operationID := o.nextID
	o.fresh[operationID] = command
	if len(o.symbols) == 0 {
		o.handleFreshSnapshot(feedEvent{kind: eventSnapshot, operationID: operationID, generation: o.generation, entries: map[string]quoteEntry{}})
		return
	}
	ctx, cancel := combineContexts(o.feed.ctx, command.Context)
	job := snapshotJob{operationID: operationID, generation: o.generation, ctx: ctx, cancel: cancel, symbols: slices.Clone(o.symbols)}
	select {
	case o.feed.snapshotJobs <- job:
	default:
		cancel()
		delete(o.fresh, operationID)
		command.Complete(actor.Result{Generation: o.version, Err: errors.New("Alpaca snapshot worker is busy")})
	}
}

func (o *feedOwner) handleEvent(event feedEvent) *actor.Result {
	switch event.kind {
	case eventSnapshot:
		if o.active != nil && o.active.operationID == event.operationID {
			o.handleSnapshot(event)
			return nil
		}
		o.handleFreshSnapshot(event)
	case eventStreamResult:
		o.handleStreamResult(event)
	case eventQuote:
		o.handleQuote(event.quote)
	case eventConnected:
		slog.Info("Connected to Alpaca market-data stream", "feed", "IEX")
	case eventDisconnected:
		slog.Warn("Disconnected from Alpaca market-data stream; SDK will reconnect")
	case eventStreamTerminated:
		err := fmt.Errorf("Alpaca quote stream terminated: %w", event.err)
		o.streamConnected = false
		o.feed.publishStreamed([]string{})
		o.reportError(err)
		o.lifecycle = feedTerminal
		return &actor.Result{Kind: actor.Stop, Generation: o.version, Err: err}
	}
	return nil
}

func (o *feedOwner) handleSnapshot(event feedEvent) {
	mutation := o.active
	if mutation == nil || mutation.operationID != event.operationID || mutation.stage != mutationSnapshot {
		return
	}
	if err := mutation.command.Context.Err(); err != nil {
		if mutation.kind == mutationStart {
			if o.streamConnected {
				o.lifecycle = feedConnected
			} else {
				o.lifecycle = feedNew
			}
		}
		o.finishMutation(err)
		return
	}
	if event.err != nil {
		if mutation.kind == mutationStart {
			o.lifecycle = feedNew
			o.finishMutation(fmt.Errorf("seed Alpaca quote cache: %w", event.err))
		} else {
			o.finishMutation(event.err)
		}
		return
	}
	mutation.snapshot = event.entries
	o.noteStreamable(mutation.kind == mutationStart, event.entries)
	if mutation.kind == mutationStart {
		o.quotes = make(map[string]quoteEntry, len(event.entries))
		o.storeSnapshots(event.entries)
		mutation.stage = mutationConnect
		o.sendStreamJob(mutation, streamConnect, mutation.symbols)
		return
	}
	if o.lifecycle == feedNew {
		o.symbols = slices.Clone(mutation.symbols)
		o.version = mutation.version
		o.quotes = make(map[string]quoteEntry, len(event.entries))
		o.storeSnapshots(event.entries)
		o.generation++
		o.finishMutation(nil)
		return
	}
	o.beginSubscriptionChanges(mutation)
}

// noteStreamable records symbols Alpaca could snapshot so only they join the
// stream subscription (P2). Start mutations rebuild the set; fresh snapshots
// only add newly covered symbols.
func (o *feedOwner) noteStreamable(rebuild bool, entries map[string]quoteEntry) {
	if rebuild {
		o.streamable = make(map[string]struct{}, len(entries))
	}
	for symbol := range entries {
		o.streamable[symbol] = struct{}{}
	}
}

// streamableSymbols keeps only symbols with a usable snapshot; unsupported or
// unquoted tickers never block the stream subscription (P2).
func (o *feedOwner) streamableSymbols(symbols []string) []string {
	filtered := make([]string, 0, len(symbols))
	for _, symbol := range symbols {
		if _, ok := o.streamable[symbol]; ok {
			filtered = append(filtered, symbol)
		}
	}
	return filtered
}

func (o *feedOwner) beginSubscriptionChanges(mutation *feedMutation) {
	mutation.stage = mutationReconcile
	o.sendStreamJob(mutation, streamReconcile, mutation.symbols)
}

func (o *feedOwner) sendStreamJob(mutation *feedMutation, kind streamJobKind, symbols []string) {
	desired, visible := o.streamableSymbols(symbols), o.streamableSymbols(mutation.visible)
	job := streamJob{ctx: mutation.command.Context, visible: slices.Clone(visible), operationID: mutation.operationID, kind: kind, symbols: slices.Clone(desired)}
	select {
	case o.feed.streamJobs <- job:
	default:
		o.finishMutation(errors.New("Alpaca stream worker is busy"))
	}
}

func (o *feedOwner) handleStreamResult(event feedEvent) {
	mutation := o.active
	if mutation == nil || mutation.operationID != event.operationID {
		return
	}
	if mutation.stage == mutationReconcile && event.streamKind == streamReconcile && event.applied != nil {
		// The stream worker already mutated the live WebSocket before this
		// result; adopt what the server actually acknowledged even when the
		// caller gives up, so incoming ticks for subscribed symbols are not
		// dropped at handleQuote (C6).
		o.adoptStreamApplied(mutation, event.applied)
	}
	// streamConnected is true once runStreamWorker holds a live client: a
	// succeeded connect, or any reconcile (which only runs after connect).
	// Keep lifecycle as feedConnected when Start is canceled or fails after
	// connecting so later SetSymbols calls reconcile the live stream and a
	// Start retry re-reconciles instead of wedging on "already started".
	streamConnected := o.streamConnected ||
		(mutation.stage == mutationConnect && event.streamKind == streamConnect && event.err == nil) ||
		(mutation.stage == mutationReconcile && event.streamKind == streamReconcile)
	if streamConnected {
		o.streamConnected = true
	}
	if err := mutation.command.Context.Err(); err != nil {
		if mutation.kind == mutationStart {
			if streamConnected {
				if mutation.stage == mutationConnect && o.feed.StreamingSymbols() == nil {
					o.feed.publishStreamed([]string{})
				}
				o.lifecycle = feedConnected
				o.generation++
			} else {
				o.lifecycle = feedNew
			}
		}
		o.finishMutation(err)
		return
	}
	if mutation.stage == mutationConnect && event.streamKind == streamConnect {
		if event.err != nil {
			o.lifecycle = feedNew
			o.finishMutation(fmt.Errorf("connect Alpaca quote stream: %w", event.err))
			return
		}
		o.beginSubscriptionChanges(mutation)
		return
	}
	if mutation.stage == mutationReconcile && event.streamKind == streamReconcile {
		if event.err != nil {
			if mutation.kind == mutationStart {
				o.lifecycle = feedConnected
				o.generation++
			}
			o.finishMutation(fmt.Errorf("reconcile Alpaca quote stream: %w", event.err))
			return
		}
		switch mutation.kind {
		case mutationStart:
			o.lifecycle = feedStarted
			o.generation++
			o.finishMutation(nil)
		case mutationVisibility:
			o.visible = slices.Clone(mutation.visible)
			o.finishMutation(nil)
		default:
			o.commitSymbols(mutation)
		}
	}
}

// adoptStreamApplied aligns owner state with the server-acknowledged stream
// set: every applied symbol joins the logical set and its snapshot entry
// becomes the live-quote template, so ticks keep flowing after a canceled or
// partially failed reconcile (C6).
func (o *feedOwner) adoptStreamApplied(mutation *feedMutation, applied []string) {
	o.feed.publishStreamed(applied)
	for _, symbol := range applied {
		if !contains(o.symbols, symbol) {
			o.symbols = append(o.symbols, symbol)
			slices.Sort(o.symbols)
		}
		if _, exists := o.quotes[symbol]; !exists {
			if entry, ok := mutation.snapshot[symbol]; ok {
				o.quotes[symbol] = entry
			}
		}
	}
}

func (o *feedOwner) commitSymbols(mutation *feedMutation) {
	removed := difference(o.symbols, mutation.symbols)
	for _, symbol := range removed {
		delete(o.quotes, symbol)
		delete(o.streamable, symbol)
	}
	o.symbols = slices.Clone(mutation.symbols)
	o.version = mutation.version
	o.storeSnapshots(mutation.snapshot)
	o.generation++
	o.finishMutation(nil)
}

func (o *feedOwner) finishMutation(err error) {
	if o.active == nil {
		return
	}
	command := o.active.command
	resultGeneration := o.version
	if err == nil && o.active.kind == mutationSetSymbols {
		resultGeneration = o.active.version
	}
	o.active = nil
	command.Complete(actor.Result{Generation: resultGeneration, Err: err})
}

func (o *feedOwner) handleFreshSnapshot(event feedEvent) {
	command, exists := o.fresh[event.operationID]
	if !exists {
		return
	}
	delete(o.fresh, event.operationID)
	if command.Context != nil && command.Context.Err() != nil {
		command.Complete(actor.Result{Generation: o.version, Err: command.Context.Err()})
		return
	}
	if event.err != nil {
		command.Complete(actor.Result{Generation: o.version, Err: event.err})
		return
	}
	if event.generation != o.generation {
		command.Complete(actor.Result{Generation: o.version, Err: errors.New("Alpaca snapshot superseded by symbol change")})
		return
	}
	o.noteStreamable(false, event.entries)
	o.storeSnapshots(event.entries)
	command.Complete(actor.Result{Generation: o.version, Quotes: o.snapshotQuotes()})
}

func (o *feedOwner) snapshotQuotes() []c.QuoteUpdate {
	quotes := make([]c.QuoteUpdate, 0, len(o.symbols))
	for _, symbol := range o.symbols {
		entry, exists := o.quotes[symbol]
		if !exists {
			continue
		}
		quotes = append(quotes, c.NewQuoteUpdate(entry.quote, o.version, entry.timestamp.UnixNano()))
	}
	return quotes
}

func (o *feedOwner) storeSnapshots(entries map[string]quoteEntry) {
	for symbol, entry := range entries {
		current, exists := o.quotes[symbol]
		if exists && (entry.timestamp.Before(current.timestamp) || (entry.timestamp.Equal(current.timestamp) && current.live)) {
			continue
		}
		entry.live = false
		o.quotes[symbol] = entry
	}
}

func (o *feedOwner) handleQuote(quote stream.Quote) {
	if !validQuote(quote.BidPrice, quote.AskPrice) || !contains(o.symbols, quote.Symbol) {
		return
	}
	entry, exists := o.quotes[quote.Symbol]
	if !exists || (!entry.timestamp.IsZero() && !quote.Timestamp.IsZero() && quote.Timestamp.Before(entry.timestamp)) {
		return
	}
	price := midpoint(quote.BidPrice, quote.AskPrice)
	if entry.quote.QuotePrice.Price == price {
		if quote.Timestamp.After(entry.timestamp) {
			entry.timestamp = quote.Timestamp
		}
		entry.live = true
		o.quotes[quote.Symbol] = entry
		return
	}
	entry.quote.QuotePrice.Price = price
	setPriceChange(&entry.quote, price)
	if quote.Timestamp.After(entry.timestamp) {
		entry.timestamp = quote.Timestamp
	}
	entry.live = true
	o.quotes[quote.Symbol] = entry
	update := c.NewQuoteUpdate(entry.quote, o.version, quote.Timestamp.UnixNano())
	o.feed.outbound.Deliver(quote.Symbol, update)
}

func (o *feedOwner) reportError(err error) {
	if o.feed.chanError == nil {
		slog.Error("Alpaca market data feed error", "error", err)
		return
	}
	select {
	case o.feed.chanError <- err:
	default:
		slog.Error("Alpaca market data feed error channel is full", "error", err)
	}
}

func difference(left, right []string) []string {
	rightSet := symbolSet(right)
	result := make([]string, 0)
	for _, symbol := range left {
		if _, exists := rightSet[symbol]; !exists {
			result = append(result, symbol)
		}
	}
	return result
}

func symbolSet(symbols []string) map[string]struct{} {
	set := make(map[string]struct{}, len(symbols))
	for _, symbol := range symbols {
		set[symbol] = struct{}{}
	}
	return set
}

func keys(symbols map[string]struct{}) []string {
	result := make([]string, 0, len(symbols))
	for symbol := range symbols {
		result = append(result, symbol)
	}
	slices.Sort(result)
	return result
}

func contains(symbols []string, target string) bool {
	index, found := slices.BinarySearch(symbols, target)
	return found && index < len(symbols)
}
