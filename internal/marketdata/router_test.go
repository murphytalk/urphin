package mktdata

import (
	"slices"
	"testing"

	c "github.com/murphytalk/urphin/internal"
)

func TestRouterGenerationRevisionNameAndPrune(t *testing.T) {
	r := newRouter(0)
	yahoo := c.NewQuoteUpdate(c.AssetQuote{Symbol: "AAPL", Name: "Apple", QuoteSource: c.QuoteSourceYahoo}, 0, 0)
	if _, ok := r.accept(c.QuoteSourceYahoo, yahoo, "AAPL", 0); !ok {
		t.Fatal("Yahoo name rejected")
	}
	live := c.NewQuoteUpdate(c.AssetQuote{Symbol: "AAPL", QuoteSource: c.QuoteSourceAlpaca}, 1, 2)
	if _, ok := r.accept(c.QuoteSourceAlpaca, live, "AAPL", 1); ok {
		t.Fatal("future generation accepted early")
	}
	ready := r.setGeneration(c.QuoteSourceAlpaca, 1)
	if len(ready) != 1 {
		t.Fatalf("pending quotes = %d", len(ready))
	}
	accepted, ok := r.accept(c.QuoteSourceAlpaca, ready[0], "AAPL", 1)
	if !ok || accepted.Name != "Apple" {
		t.Fatalf("accepted quote = %+v, ok=%t", accepted, ok)
	}
	older := live
	older.Revision = 1
	if _, ok := r.accept(c.QuoteSourceAlpaca, older, "AAPL", 1); ok {
		t.Fatal("older revision accepted")
	}
	r.prune(nil)
	if len(r.versions) != 0 || len(r.fundamentals) != 0 {
		t.Fatalf("router retained removed symbol: versions=%v names=%v", r.versions, r.fundamentals)
	}
}

func TestRouterPreservesYahooFundamentalsAndProviderVolume(t *testing.T) {
	r := newRouter(0)
	yahoo := c.NewQuoteUpdate(c.AssetQuote{Symbol: "AAPL", Name: "Apple", Fundamental: &c.Fundamental{Ticker: "AAPL", Name: "Apple", FiftyTwoWeekHigh: 200, FiftyTwoWeekLow: 80}, QuoteExtended: c.QuoteExtended{MarketCap: 1000, Volume: 300}}, 0, 0)
	r.accept(c.QuoteSourceYahoo, yahoo, "AAPL", 0)
	live := c.NewQuoteUpdate(c.AssetQuote{Symbol: "AAPL", QuoteExtended: c.QuoteExtended{Volume: 400}}, 0, 0)
	got, ok := r.accept(c.QuoteSourceAlpaca, live, "AAPL", 0)
	if !ok || got.Name != "Apple" || got.QuoteExtended != (c.QuoteExtended{MarketCap: 1000, Volume: 400}) || got.Fundamental == nil || got.Fundamental.FiftyTwoWeekHigh != 200 || got.Fundamental.FiftyTwoWeekLow != 80 {
		t.Fatalf("merged quote = %+v", got)
	}
	yahoo.QuoteExtended.MarketCap = 2000
	r.accept(c.QuoteSourceYahoo, yahoo, "AAPL", 0)
	got, _ = r.accept(c.QuoteSourceAlpaca, live, "AAPL", 0)
	if got.QuoteExtended.MarketCap != 2000 {
		t.Fatalf("stale market cap = %v", got.QuoteExtended.MarketCap)
	}
}

// A stale burst tick arriving behind a newer one must not replace the newer
// pending price while keeping its inflated revision: the replay carries the
// newest revision's price-bearing fields, and the stale gate rejects the
// stale tick after replay.
func TestRouterPendingMergeKeepsNewerRevisionPrice(t *testing.T) {
	r := newRouter(0)
	newer := c.NewQuoteUpdate(c.AssetQuote{Symbol: "AAPL", QuotePrice: c.QuotePrice{Price: 105}}, 2, 5)
	if _, ok := r.accept(c.QuoteSourceAlpaca, newer, "AAPL", 3); ok {
		t.Fatal("future generation accepted early")
	}
	stale := c.NewQuoteUpdate(c.AssetQuote{Symbol: "AAPL", QuotePrice: c.QuotePrice{Price: 100}}, 2, 3)
	if _, ok := r.accept(c.QuoteSourceAlpaca, stale, "AAPL", 3); ok {
		t.Fatal("future generation accepted early")
	}
	ready := r.setGeneration(c.QuoteSourceAlpaca, 2)
	if len(ready) != 1 {
		t.Fatalf("replayed pending updates = %d", len(ready))
	}
	if ready[0].QuotePrice == nil || ready[0].QuotePrice.Price != 105 || ready[0].Revision != 5 {
		t.Fatalf("replayed AAPL = price %v revision %d, want the newest revision's 105/5", ready[0].QuotePrice, ready[0].Revision)
	}
	if _, ok := r.accept(c.QuoteSourceAlpaca, ready[0], "AAPL", 3); !ok {
		t.Fatal("replayed update rejected")
	}
	if _, ok := r.accept(c.QuoteSourceAlpaca, stale, "AAPL", 3); ok {
		t.Fatal("stale revision accepted after replay")
	}
}

// A burst of same-symbol future-generation ticks must not crowd out pending
// updates for other symbols, and the replayed tick carries the newest price.
func TestRouterPendingCoalescesBurstsPerSymbol(t *testing.T) {
	r := newRouter(0)
	for i := range 10 {
		burst := c.NewQuoteUpdate(c.AssetQuote{Symbol: "AAPL", QuotePrice: c.QuotePrice{Price: float64(100 + i)}}, 2, int64(i))
		if _, ok := r.accept(c.QuoteSourceAlpaca, burst, "AAPL", 3); ok {
			t.Fatal("future generation accepted early")
		}
	}
	other := c.NewQuoteUpdate(c.AssetQuote{Symbol: "MSFT", QuotePrice: c.QuotePrice{Price: 50}}, 2, 1)
	if _, ok := r.accept(c.QuoteSourceAlpaca, other, "MSFT", 3); ok {
		t.Fatal("future generation accepted early")
	}
	ready := r.setGeneration(c.QuoteSourceAlpaca, 2)
	if len(ready) != 2 || ready[0].Symbol != "AAPL" || ready[1].Symbol != "MSFT" {
		t.Fatalf("replayed pending updates = %+v, want one AAPL plus MSFT in sorted order", ready)
	}
	if ready[0].QuotePrice.Price != 109 || ready[0].Revision != 9 {
		t.Fatalf("replayed AAPL = price %v revision %d, want the newest burst tick 109/9", ready[0].QuotePrice.Price, ready[0].Revision)
	}
}

// A metadata-only pending update arriving behind a priced one preserves the
// price, and a priced one behind metadata-only preserves the metadata.
func TestRouterPendingMergePreservesMetadataAndPrice(t *testing.T) {
	r := newRouter(0)
	priced := c.NewQuoteUpdate(c.AssetQuote{Symbol: "AAPL", QuotePrice: c.QuotePrice{Price: 100}}, 2, 5)
	if _, ok := r.accept(c.QuoteSourceAlpaca, priced, "AAPL", 3); ok {
		t.Fatal("future generation accepted early")
	}
	metadataOnly := c.QuoteUpdate{
		Symbol: "AAPL", Name: "Apple", Generation: 2,
		Fundamental:   &c.Fundamental{Ticker: "AAPL", Sector: "Tech"},
		QuoteExtended: c.QuoteExtended{MarketCap: 1000, Volume: 200},
	}
	if _, ok := r.accept(c.QuoteSourceAlpaca, metadataOnly, "AAPL", 3); ok {
		t.Fatal("future generation accepted early")
	}
	ready := r.setGeneration(c.QuoteSourceAlpaca, 2)
	if len(ready) != 1 || ready[0].Name != "Apple" || ready[0].QuotePrice == nil || ready[0].QuotePrice.Price != 100 ||
		ready[0].Revision != 5 || ready[0].Fundamental == nil || ready[0].Fundamental.Sector != "Tech" ||
		ready[0].QuoteExtended != (c.QuoteExtended{MarketCap: 1000, Volume: 200}) {
		t.Fatalf("merged pending update (metadata behind priced) = %+v", ready)
	}

	// Reverse order: priced update arriving behind metadata-only preserves metadata.
	r2 := newRouter(0)
	if _, ok := r2.accept(c.QuoteSourceAlpaca, metadataOnly, "AAPL", 3); ok {
		t.Fatal("future generation accepted early")
	}
	if _, ok := r2.accept(c.QuoteSourceAlpaca, priced, "AAPL", 3); ok {
		t.Fatal("future generation accepted early")
	}
	ready = r2.setGeneration(c.QuoteSourceAlpaca, 2)
	if len(ready) != 1 || ready[0].Name != "Apple" || ready[0].QuotePrice == nil || ready[0].QuotePrice.Price != 100 ||
		ready[0].Revision != 5 || ready[0].Fundamental == nil || ready[0].Fundamental.Sector != "Tech" ||
		ready[0].QuoteExtended != (c.QuoteExtended{MarketCap: 1000, Volume: 200}) {
		t.Fatalf("merged pending update (priced behind metadata) = %+v", ready)
	}
}

func TestRouterPendingCoalesceClonesIncomingPrice(t *testing.T) {
	r := newRouter(0)
	first := c.NewQuoteUpdate(c.AssetQuote{Symbol: "AAPL", QuotePrice: c.QuotePrice{Price: 100}}, 2, 1)
	if _, ok := r.accept(c.QuoteSourceAlpaca, first, "AAPL", 3); ok {
		t.Fatal("future generation accepted early")
	}
	second := c.NewQuoteUpdate(c.AssetQuote{Symbol: "AAPL", QuotePrice: c.QuotePrice{Price: 105}}, 2, 2)
	if _, ok := r.accept(c.QuoteSourceAlpaca, second, "AAPL", 3); ok {
		t.Fatal("future generation accepted early")
	}
	second.QuotePrice.Price = 999
	ready := r.setGeneration(c.QuoteSourceAlpaca, 2)
	if len(ready) != 1 || ready[0].QuotePrice == nil || ready[0].QuotePrice.Price != 105 {
		t.Fatalf("replayed price = %+v, want isolated copy 105", ready)
	}
}

// An explicit capacity bounds distinct parked symbols per generation;
// same-symbol bursts never consume extra slots. ensureCapacity keeps the
// capacity at or above the subscribed union so demanded symbols are parked.
func TestRouterPendingCapacityAndOverflow(t *testing.T) {
	r := newRouter(3)
	for _, symbol := range []string{"A", "B", "C"} {
		for i := range 5 {
			update := c.NewQuoteUpdate(c.AssetQuote{Symbol: symbol, QuotePrice: c.QuotePrice{Price: float64(i)}}, 2, int64(i))
			if _, ok := r.accept(c.QuoteSourceAlpaca, update, symbol, 3); ok {
				t.Fatal("future generation accepted early")
			}
		}
	}
	overflow := c.NewQuoteUpdate(c.AssetQuote{Symbol: "D", QuotePrice: c.QuotePrice{Price: 1}}, 2, 1)
	if _, ok := r.accept(c.QuoteSourceAlpaca, overflow, "D", 3); ok {
		t.Fatal("future generation accepted early")
	}
	if pending := r.pending[c.QuoteSourceAlpaca][2]; len(pending) != 3 {
		t.Fatalf("pending map = %+v, want 3 coalesced symbols", pending)
	}
	if _, dropped := r.pending[c.QuoteSourceAlpaca][2]["D"]; dropped {
		t.Fatal("overflow symbol D was parked")
	}
	ready := r.setGeneration(c.QuoteSourceAlpaca, 2)
	got := make([]string, 0, len(ready))
	for _, update := range ready {
		got = append(got, update.Symbol)
	}
	if !slices.Equal(got, []string{"A", "B", "C"}) {
		t.Fatalf("replayed symbols = %v, want A B C", got)
	}
}

// Growing the capacity with the subscribed union parks a burst across more
// distinct symbols than the configured queue size and replays all of them.
func TestRouterPendingCapacityGrowsWithUnion(t *testing.T) {
	r := newRouter(3)
	r.ensureCapacity(5)
	symbols := []string{"A", "B", "C", "D", "E"}
	for _, symbol := range symbols {
		update := c.NewQuoteUpdate(c.AssetQuote{Symbol: symbol, QuotePrice: c.QuotePrice{Price: 1}}, 2, 1)
		if _, ok := r.accept(c.QuoteSourceAlpaca, update, symbol, 3); ok {
			t.Fatal("future generation accepted early")
		}
	}
	if pending := r.pending[c.QuoteSourceAlpaca][2]; len(pending) != 5 {
		t.Fatalf("pending map = %d symbols, want all 5 parked", len(pending))
	}
	if ready := r.setGeneration(c.QuoteSourceAlpaca, 2); len(ready) != 5 {
		t.Fatalf("replayed %d updates, want 5", len(ready))
	}
}
