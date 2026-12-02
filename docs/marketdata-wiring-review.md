# Market-data wiring review

The portfolio service owns the quote subscription shared by Home and the dashboard. A watchlist switch changes stream priority. Both views can continue to value holdings outside the selected watchlist from the same snapshot. The [ownership diagram](marketdata-actor-model.md#wiring) traces the path from provider to screen.

## Changes

- [x] **Share the feed command client.** Alpaca and Longport previously implemented the same request, cancellation, reply and stop protocol. Both now use `actor.Client`. Each provider still owns its SDK workers and terminal error. A caller waiting in `Stop` returns after those workers finish. Schwab has additional option commands and Yahoo has a polling loop, so each keeps its own command handling. [Shared client](../internal/marketdata/mktfeed/actor/client.go)
- [x] **Calculate provider demand once per change.** Startup, late registration and subscription changes now use `reconcileProviders`. It computes the symbol union and watchlist priority once, filters both for each provider, then publishes the whole change under the provider lock. Previously, separate setters could wake a worker between updates. Yahoo startup also queued two polling lists, the first of which could include FX pairs reserved for the currency monitor. [Service reconciliation](../internal/marketdata/subscription.go) and [provider worker](../internal/marketdata/provider.go)
- [x] **Reuse session state in the UI.** Both UI entry points attach the portfolio to the service held in `AppCtx.MktData`. The asynchronous startup message now carries only the outcome of starting that service. The summary reads normalized FX pairs and indexes from the portfolio snapshot, eliminating a second FX normalization pass and two model fields. [Startup](../tui/ui/startup.go), [Home](../tui/ui/home-screen.go) and [summary input](../tui/ui/portfolio.go)

## Acceptance checks

| Dependency | Check | Result |
|---|---|---|
| Shared command client | Cancel a request after the owner accepts it. Exercise repeated stop, terminal errors and worker shutdown in the feed suites. | Passed under the race detector. |
| Provider reconciliation | Exercise prestart seeds, ordered startup polling with configured FX, periodic retry and watchlist priority at stream capacity. | Four focused tests passed across 20 runs each under the race detector. |
| UI startup and portfolio | Start through Bubble Tea, open the dashboard twice and verify Home and the dashboard use one portfolio subscription. | Passed in the default and extension race suites. |
| Both build variants | Run `make check`, `make public` and `make extension`. | Tests, vet, formatting and both builds passed. |

The checks used local test feeds and random market data. Live broker sessions were outside this review.
