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
	if q.merge != nil {
		value = q.merge(q.pending[key], value)
	}
	q.pending[key] = value
	q.mu.Unlock()
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

// SetOutput swaps the pump's target channel; a nil channel parks values.
func (q *CoalescingQueue[K, V]) SetOutput(output chan<- V) {
	q.mu.Lock()
	q.output = output
	q.mu.Unlock()
}

// Close stops the pump and waits for it. Undelivered values are dropped and
// the output channel is left open for its owner to close.
func (q *CoalescingQueue[K, V]) Close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.once.Do(func() { close(q.stop) })
	<-q.done
}

// take swaps out the pending values and returns the current output channel.
func (q *CoalescingQueue[K, V]) take() (map[K]V, chan<- V) {
	q.mu.Lock()
	defer q.mu.Unlock()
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
				select {
				case output <- pending[key]:
				case <-q.stop:
					return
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
