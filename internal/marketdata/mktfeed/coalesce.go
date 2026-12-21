package mktfeed

import (
	"cmp"
	"maps"
	"slices"
	"sync"
)

// CoalescingQueue keeps the newest value per key and hands them to an output
// channel through a dedicated pump goroutine. A burst therefore overwrites
// stale ticks for the same key instead of dropping other keys, and the pump is
// the only sender on the output channel, so readers can never observe an older
// value for a key after a newer one.
type CoalescingQueue[K cmp.Ordered, V any] struct {
	mu      sync.Mutex
	pending map[K]V
	output  chan<- V
	merge   func(existing, incoming V) V
	notify  chan struct{}
	stop    chan struct{}
	done    chan struct{}
	closed  bool
	once    sync.Once
}

// NewCoalescingQueue starts a queue pumping into output. A nil output parks
// values until SetOutput provides one. The merge hook combines an incoming
// value with the still-undelivered value for the same key; nil keeps the
// incoming value.
func NewCoalescingQueue[K cmp.Ordered, V any](output chan<- V, merge func(existing, incoming V) V) *CoalescingQueue[K, V] {
	q := &CoalescingQueue[K, V]{
		pending: make(map[K]V), output: output, merge: merge,
		notify: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}),
	}
	go q.pump()
	return q
}

// Deliver coalesces value under key and wakes the pump. It never blocks and is
// a no-op after Close.
func (q *CoalescingQueue[K, V]) Deliver(key K, value V) {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	if existing, ok := q.pending[key]; ok && q.merge != nil {
		value = q.merge(existing, value)
	}
	q.pending[key] = value
	q.mu.Unlock()
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

// SetOutput swaps the pump's target channel; a nil channel parks values. A
// non-nil channel wakes the pump so values parked under a nil output flush.
func (q *CoalescingQueue[K, V]) SetOutput(output chan<- V) {
	q.mu.Lock()
	q.output = output
	q.mu.Unlock()
	if output == nil {
		return
	}
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

// Close stops the pump, flushes still-parked values into the output channel,
// and waits for the pump to exit. Values beyond the remaining output-buffer
// capacity (or parked with no output set) are dropped; the output channel
// stays open for its owner to close.
func (q *CoalescingQueue[K, V]) Close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.once.Do(func() { close(q.stop) })
	<-q.done
	q.flush()
}

// flush moves parked values into the output channel without blocking. It runs
// after the pump has exited, so the flush is the only sender.
func (q *CoalescingQueue[K, V]) flush() {
	q.mu.Lock()
	pending := q.pending
	q.pending = nil
	output := q.output
	q.mu.Unlock()
	for _, key := range slices.Sorted(maps.Keys(pending)) {
		select {
		case output <- pending[key]:
		default:
			return
		}
	}
}

// take swaps out the pending values and returns the current output channel.
// A nil output or an empty batch parks everything in place: the batch must
// survive the pump iteration so a later SetOutput can still deliver it.
func (q *CoalescingQueue[K, V]) take() (map[K]V, chan<- V) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.output == nil || len(q.pending) == 0 {
		return nil, nil
	}
	pending := q.pending
	q.pending = make(map[K]V)
	return pending, q.output
}

func (q *CoalescingQueue[K, V]) pump() {
	defer close(q.done)
	for {
		pending, output := q.take()
		if len(pending) != 0 && output != nil {
			for _, key := range slices.Sorted(maps.Keys(pending)) {
				// Deliver whenever the buffer has room, even during shutdown;
				// only a blocked send yields to stop, so a concurrent Close
				// loses nothing the remaining buffer could hold.
				select {
				case output <- pending[key]:
				default:
					select {
					case output <- pending[key]:
					case <-q.stop:
						return
					}
				}
			}
		}
		select {
		case <-q.notify:
		case <-q.stop:
			return
		}
	}
}
