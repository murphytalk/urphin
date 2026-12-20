package mktdata

import (
	"context"
	"strings"
	"testing"
	"time"

	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/marketdata/mktfeed"
)

func TestRequestFxPairRatesWaitsForQueueSpace(t *testing.T) {
	requests := make(chan []string, 1)
	pairRequests := make(chan []string, 1)
	requests <- []string{"occupied"}
	done := make(chan error, 1)
	go func() {
		done <- requestFxPairRates(context.Background(), []string{"EURUSD", "EURJPY"}, "USD", requests, pairRequests)
	}()
	// Both queues stay blocked at first: the send must wait, not drop.
	time.Sleep(50 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("requestFxPairRates returned early with %v instead of waiting", err)
	default:
	}
	<-requests // unblock: drop the pre-filled entry
	currencies := <-requests
	pairs := <-pairRequests
	if len(currencies) != 1 || currencies[0] != "EUR" {
		t.Errorf("currency request = %v, want [EUR]", currencies)
	}
	if len(pairs) != 1 || pairs[0] != "EURJPY" {
		t.Errorf("pair request = %v, want [EURJPY]", pairs)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("requestFxPairRates error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("requestFxPairRates did not complete after the queue drained")
	}
}

func TestRequestFxPairRatesTimesOutWhenQueueStaysFull(t *testing.T) {
	requests := make(chan []string, 1)
	pairRequests := make(chan []string, 1)
	requests <- []string{"occupied"}
	pairRequests <- []string{"occupied"}
	err := requestFxPairRates(context.Background(), []string{"EURUSD", "EURJPY"}, "USD", requests, pairRequests)
	if err == nil || !strings.Contains(err.Error(), "full") {
		t.Fatalf("requestFxPairRates error = %v, want queue-full timeout", err)
	}
}

// TestFxSendDoesNotRaceCoveredSymbols keeps the FX send path honest: the
// request must be computed while Service.mu is held, because the run loop
// writes coveredSymbols under that lock.
func TestFxSendDoesNotRaceCoveredSymbols(t *testing.T) {
	service := newTestMktData(t, map[c.QuoteSource]mktfeed.MktDataFeed{c.QuoteSourceAlpaca: &testMktDataFeed{}})
	service.mu.Lock()
	service.fxPairSet["EURJPY"] = struct{}{}
	service.ctx = context.Background()
	service.mu.Unlock()

	drain := make(chan struct{})
	go func() {
		for {
			select {
			case <-service.fxRequests:
			case <-service.fxPairRequests:
			case <-drain:
				return
			}
		}
	}()
	defer close(drain)

	keep, err := service.SubscribeWithVisibility([]string{"AAA"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer keep.Close()

	go func() {
		for i := 0; i < 5000; i++ {
			service.chanQuotes <- c.QuoteUpdate{
				Symbol: "AAA", Class: c.AssetClassStock, QuoteSource: c.QuoteSourceAlpaca,
				QuotePrice: &c.QuotePrice{Price: float64(i + 1)},
			}
		}
	}()
	for i := 0; i < 5000; i++ {
		sub, err := service.SubscribeWithVisibility([]string{"EURJPY"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		sub.Close()
	}
}
