package mktfeed

import (
	"sync"
	"testing"
	"time"
)

// The pump flushes concurrently, so only convergence is deterministic: the
// final delivered value per key is the last one delivered to the queue, and a
// key delivered N times reaches the output at most... once per flush batch.
func TestCoalescingQueueKeepsLatestPerKeyAndDeliversOthers(t *testing.T) {
	output := make(chan int, 8)
	merge := func(existing, incoming int) int { return incoming }
	queue := NewCoalescingQueue[string, int](output, merge)
	t.Cleanup(queue.Close)

	for i := range 6 {
		queue.Deliver("A", i)
	}
	queue.Deliver("B", 100)
	queue.Deliver("C", 200)
	queue.Deliver("C", 300)

	last := make(map[string]int)
	deadline := time.Now().Add(2 * time.Second)
	idle := 0
	for time.Now().Before(deadline) {
		select {
		case got := <-output:
			idle = 0
			switch got {
			case 100:
				last["B"] = got
			case 300:
				last["C"] = got
			default:
				last["A"] = got
			}
		case <-time.After(20 * time.Millisecond):
			idle++
			if idle >= 3 && last["A"] == 5 && last["B"] == 100 && last["C"] == 300 {
				return
			}
		}
	}
	t.Fatalf("coalesced tail = %+v, want A=5 B=100 C=300", last)
}

func TestCoalescingQueueMergeHookCombinesUndeliveredValues(t *testing.T) {
	output := make(chan int, 1)
	// Merge keeps the incoming value but preserves a positive existing one.
	queue := NewCoalescingQueue[string, int](output, func(existing, incoming int) int {
		if incoming == 0 {
			return existing
		}
		return incoming
	})
	t.Cleanup(queue.Close)

	queue.Deliver("A", 42)
	queue.Deliver("A", 0)
	if got := <-output; got != 42 {
		t.Fatalf("merged value = %d, want 42", got)
	}
}

// The pump is the only sender, so a reader consuming while a writer delivers
// must observe a non-decreasing value sequence per key: coalescing drops
// superseded values before they reach the channel.
func TestCoalescingQueueConcurrentReaderNeverSeesOlderValueAfterNewer(t *testing.T) {
	output := make(chan int, 2)
	queue := NewCoalescingQueue[string, int](output, nil)
	t.Cleanup(queue.Close)

	const bursts = 2000
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; i <= bursts; i++ {
			queue.Deliver("A", i)
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		previous := 0
		for value := 0; value != bursts; {
			select {
			case value = <-output:
				if value < previous {
					t.Errorf("regressed from %d to %d", previous, value)
					return
				}
				previous = value
			case <-time.After(2 * time.Second):
				t.Errorf("timed out waiting for %d after %d", bursts, previous)
				return
			}
		}
	}()
	wg.Wait()
}

func TestCoalescingQueueParksValuesUntilOutputIsSet(t *testing.T) {
	queue := NewCoalescingQueue[string, int](nil, nil)
	output := make(chan int, 2)
	queue.Deliver("A", 1)
	queue.Deliver("B", 2)
	queue.SetOutput(output)
	if got := <-output; got != 1 {
		t.Fatalf("parked value = %d, want 1", got)
	}
	if got := <-output; got != 2 {
		t.Fatalf("parked value = %d, want 2", got)
	}
	queue.Close()
}

func TestCoalescingQueueCloseDropsUndeliveredAndIgnoresLateDeliver(t *testing.T) {
	// An unbuffered output with no reader parks the pump mid-send so nothing
	// can reach the output before Close.
	output := make(chan int)
	queue := NewCoalescingQueue[string, int](output, nil)
	queue.Deliver("A", 1)
	queue.Deliver("B", 2)
	queue.Close()
	select {
	case got := <-output:
		t.Fatalf("close dropped pending values but delivered %d", got)
	default:
	}
	queue.Deliver("A", 2)
	select {
	case got := <-output:
		t.Fatalf("deliver after close produced %d", got)
	default:
	}
	queue.Close() // idempotent
}
