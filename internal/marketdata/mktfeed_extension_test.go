//go:build extension

package mktdata

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/murphytalk/urphin/extension/shared/contracts"
	c "github.com/murphytalk/urphin/internal"
)

type countingFeed struct {
	testMktDataFeed
	created, stops int
	start          func(context.Context) error
	updates        chan<- contracts.OptionQuote
	applied        chan []contracts.Option
}

func newCountingFeed() *countingFeed { return &countingFeed{applied: make(chan []contracts.Option, 8)} }

func (f *countingFeed) factory(_ MktDataConfig, _ context.Context, _ chan error, _ chan c.QuoteUpdate) (MktDataFeed, error) {
	f.created++
	return f, nil
}

func (f *countingFeed) Start(ctx context.Context) error {
	if err := f.testMktDataFeed.Start(ctx); err != nil {
		return err
	}
	if f.start != nil {
		return f.start(ctx)
	}
	return nil
}
func (f *countingFeed) Stop() error                                     { f.stops++; return nil }
func (f *countingFeed) SetOptionQuotes(ch chan<- contracts.OptionQuote) { f.updates = ch }
func (f *countingFeed) SetOptions(ctx context.Context, set []contracts.Option) error {
	select {
	case f.applied <- set:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestExtraFeedStartup(t *testing.T) {
	const primary c.QuoteSource = "equity"
	for _, tc := range []struct {
		name                     string
		source, want             c.QuoteSource
		reuse, fail, unsupported bool
		warning                  string
	}{
		{name: "omitted", want: primary},
		{name: "same instance", source: primary, want: primary},
		{name: "ignore different provider", source: "second", want: primary},
		{name: "ignore explicit Yahoo", source: c.QuoteSourceYahoo, want: primary},
		{name: "ignore unknown provider", source: "missing", want: primary},
		{name: "ignore unsupported provider", source: "longport", want: primary},
		{name: "ignore missing credentials", source: c.QuoteSourceAlpaca, want: primary},
		{name: "ignore failing provider", source: "second", want: primary, fail: true},
		{name: "dedicated", source: "second", want: "second", unsupported: true},
		{name: "already running", source: "second", want: "second", reuse: true, unsupported: true},
		{name: "explicit Yahoo", unsupported: true, source: c.QuoteSourceYahoo, want: c.QuoteSourceYahoo},
		{name: "unknown", unsupported: true, source: "missing", want: c.QuoteSourceYahoo, warning: "unknown market-data provider"},
		{name: "unsupported", unsupported: true, source: "longport", want: c.QuoteSourceYahoo, warning: "does not support"},
		{name: "unsupported primary", source: primary, want: c.QuoteSourceYahoo, unsupported: true, warning: "does not support"},
		{name: "missing credentials", unsupported: true, source: c.QuoteSourceAlpaca, want: c.QuoteSourceYahoo, warning: "secret"},
		{name: "partial start failure", unsupported: true, source: "second", want: c.QuoteSourceYahoo, fail: true, warning: "login refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			yahoo, equity, second := newCountingFeed(), newCountingFeed(), newCountingFeed()
			feeds := map[c.QuoteSource]MktDataFeed{c.QuoteSourceYahoo: yahoo}
			if tc.reuse {
				feeds["second"] = second
			}
			s := newService(feeds, lifecycleNew, 10)
			t.Cleanup(func() { s.Stop() })
			s.factories[primary] = equity.factory
			if tc.unsupported {
				s.factories[primary] = func(MktDataConfig, context.Context, chan error, chan c.QuoteUpdate) (MktDataFeed, error) {
					equity.created++
					return &equity.testMktDataFeed, nil
				}
			}
			s.factories["second"] = second.factory
			if tc.fail {
				second.start = func(context.Context) error { return errors.New("login refused") }
			}
			contract := contracts.Option{Ticker: "SPY", Expiry: "2027-01-15", CP: "C", Strike: 100}
			sub, err := s.SubscribeOption([]contracts.Option{contract})
			if err != nil {
				t.Fatal(err)
			}
			stock, err := s.Subscribe([]string{"SPY"})
			if err != nil {
				t.Fatal(err)
			}
			equity.quotes = []c.AssetQuote{{Symbol: "SPY", QuotePrice: c.QuotePrice{Price: 10}, QuoteSource: primary, Class: c.AssetClassStock}}
			var logs bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			defer slog.SetDefault(prev)
			err = s.Start(MktDataConfig{CachePath: filepath.Join(t.TempDir(), "cache"), Cfg: &c.Config{App: c.AppCfg{MktDataFeed: primary, OptionMktDataFeed: tc.source}}})
			if err != nil {
				t.Fatal(err)
			}
			select {
			case q := <-stock.Updates():
				if q.QuotePrice == nil || q.QuotePrice.Price != 10 {
					t.Fatalf("equity quote = %+v", q)
				}
			case <-time.After(time.Second):
				t.Fatal("missing equity quote")
			}
			live := map[c.QuoteSource]*countingFeed{primary: equity, "second": second, c.QuoteSourceYahoo: yahoo}[tc.want]
			for _, f := range []*countingFeed{yahoo, equity, second} {
				if f != live && f != yahoo {
					continue
				}
				select {
				case set := <-f.applied:
					if !slices.Equal(set, []contracts.Option{contract}) {
						t.Fatalf("contract demand = %v", set)
					}
				case <-time.After(time.Second):
					t.Fatal("missing contract subscription")
				}
			}
			// The publisher is bound before SetOptions reports the applied set.
			live.updates <- contracts.OptionQuote{Option: contract, QuoteSource: tc.want, LastPrice: 4}
			select {
			case q := <-sub.Updates():
				if q.LastPrice != 4 || q.QuoteSource != tc.want {
					t.Fatalf("contract quote = %+v", q)
				}
			case <-time.After(time.Second):
				t.Fatal("missing contract quote")
			}
			if err := s.Stop(); err != nil {
				t.Fatal(err)
			}
			if err := s.Stop(); err != nil {
				t.Fatal(err)
			}
			if equity.created != 1 || equity.starts != 1 || (!tc.unsupported && equity.stops != 1) {
				t.Fatalf("equity factory/start/stop %d/%d/%d", equity.created, equity.starts, equity.stops)
			}
			if yahoo.starts != 1 || yahoo.stops != 1 {
				t.Fatalf("Yahoo start/stop %d/%d", yahoo.starts, yahoo.stops)
			}
			var wantFactory, wantStart int
			if tc.want == "second" || tc.fail && tc.unsupported {
				wantStart = 1
				if !tc.reuse {
					wantFactory = 1
				}
			}
			if second.created != wantFactory || second.starts != wantStart || second.stops != wantStart {
				t.Fatalf("second factory/start/stop %d/%d/%d", second.created, second.starts, second.stops)
			}
			if !tc.reuse && (len(second.sets) > 0 || second.snapshotReads > 0) {
				t.Fatal("dedicated provider received equity work")
			}
			mode := "shared"
			switch {
			case tc.warning != "":
				mode = "fallback"
			case tc.want == c.QuoteSourceYahoo:
				mode = "yahoo"
			case tc.want != primary && !tc.reuse:
				mode = "dedicated"
			}
			for _, entry := range []string{
				`level=INFO msg="Selected equity market-data feed" source=equity`,
				`level=INFO msg="Selected option market-data feed" source=` + string(tc.want) + " mode=" + mode,
			} {
				if !strings.Contains(logs.String(), entry) {
					t.Errorf("missing feed selection %q in %s", entry, logs.String())
				}
			}
			if tc.warning == "" && strings.Contains(logs.String(), "Using Yahoo for option quotes") {
				t.Fatalf("unexpected option feed warning: %s", logs.String())
			}
			if tc.warning != "" && (!strings.Contains(logs.String(), tc.warning) || !strings.Contains(logs.String(), "source="+string(tc.source))) {
				t.Fatalf("missing selection warning: %s", logs.String())
			}
		})
	}
}

type equityOnlyFeed struct {
	MktDataFeed
	countingFeed *countingFeed
}

func (f *equityOnlyFeed) Start(ctx context.Context) error { return f.countingFeed.Start(ctx) }
func (f *equityOnlyFeed) Stop() error                     { return f.countingFeed.Stop() }

func TestExtraFeedWaitsForPrimaryAndCancelsStartup(t *testing.T) {
	for _, failPrimary := range []bool{true, false} {
		t.Run(map[bool]string{true: "primary failure", false: "stop during dedicated start"}[failPrimary], func(t *testing.T) {
			primary, extra := newCountingFeed(), newCountingFeed()
			entered, release, extraEntered := make(chan struct{}), make(chan struct{}), make(chan struct{})
			primary.start = func(ctx context.Context) error {
				close(entered)
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-release:
				}
				if failPrimary {
					return errors.New("primary failure")
				}
				return nil
			}
			extra.start = func(ctx context.Context) error { close(extraEntered); <-ctx.Done(); return ctx.Err() }
			s := newService(map[c.QuoteSource]MktDataFeed{c.QuoteSourceYahoo: newCountingFeed()}, lifecycleNew, 10)
			t.Cleanup(func() { s.Stop() })
			s.factories["primary"] = func(MktDataConfig, context.Context, chan error, chan c.QuoteUpdate) (MktDataFeed, error) {
				primary.created++
				return &equityOnlyFeed{MktDataFeed: &primary.testMktDataFeed, countingFeed: primary}, nil
			}
			s.factories["extra"] = extra.factory
			done := make(chan error, 1)
			cfg := MktDataConfig{CachePath: filepath.Join(t.TempDir(), "cache"), Cfg: &c.Config{App: c.AppCfg{MktDataFeed: "primary", OptionMktDataFeed: "extra"}}}
			go func() { done <- s.Start(cfg) }()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("primary never started")
			}
			select {
			case <-extraEntered:
				t.Fatal("extra started before primary")
			default:
			}
			close(release)
			if !failPrimary {
				select {
				case <-extraEntered:
				case <-time.After(time.Second):
					t.Fatal("extra never started")
				}
				if err := s.Stop(); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("unexpected successful startup")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("startup did not return")
			}
			if failPrimary && extra.created != 0 {
				t.Fatal("extra feed created after primary failed")
			}
			if !failPrimary && extra.stops != 1 {
				t.Fatalf("dedicated stops = %d", extra.stops)
			}
		})
	}
}

func TestExtraFeedRandomModeStaysOffline(t *testing.T) {
	s := newService(nil, lifecycleNew, 10)
	t.Cleanup(func() { s.Stop() })
	s.factories["network"] = func(MktDataConfig, context.Context, chan error, chan c.QuoteUpdate) (MktDataFeed, error) {
		t.Fatal("offline mode constructed a network provider")
		return nil, nil
	}
	_, err := s.SubscribeOption([]contracts.Option{{Ticker: "SPY", Expiry: "2027-01-15", CP: "C", Strike: 100}})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(MktDataConfig{RandomMktData: true, CachePath: filepath.Join(t.TempDir(), "cache"), Cfg: &c.Config{App: c.AppCfg{MktDataFeed: "network", OptionMktDataFeed: "network"}}}); err != nil {
		t.Fatal(err)
	}
	if len(s.OptionStatus()) != 0 {
		t.Fatal("offline mode attached a live contract transport")
	}
}
