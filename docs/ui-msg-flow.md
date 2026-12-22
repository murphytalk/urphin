# UI message flow and embedding guide

This guide describes the implemented home screen, not the old fake-monitor UI. It uses Bubble Tea v2 (`KeyPressMsg`, `View() tea.View`), Bubbles v2 and Lip Gloss v2; dependency versions are in [go.mod](../go.mod).

Market-data actor ownership and quote wiring are documented in the [market-data actor model](marketdata-actor-model.md).

## 1. Roles and component tree

```mermaid
flowchart TD
    App["Application resources"] --> Run["ui.RunWithStartup"]
    Run --> Home["Home model and layout"]
    Portfolio["Portfolio service"] -->|snapshot| Home
    Portfolio -->|snapshot| Dashboard["Dashboard"]
    Home --> Summary["summary.Model: native totals renderer"]
    Home --> Viewport["viewport: watchlist clipping and scrolling"]
    Viewport --> Watchlist["watchlist.Model: visible assets, sort, shared widths"]
    Watchlist --> Rows["row.Model per symbol: cells and price flash"]
    Rows --> Cells["renderCells: ANSI/display-width-safe layout"]
    Home --> CommandInput["Syntax-check input and live parser validation"]
    Home --> Chrome["Watchlist heading and footer"]
```

| Boundary | Implementation and responsibility |
|---|---|
| Application to UI | Supplies the backend, market-data service, startup function and cleanup to the UI. [Application entry point](../tui/main.go) |
| Portfolio to Home | Owns the subscription, reads quotes and publishes snapshots to observers. [Portfolio service](../shared/portfolio/service.go) |
| Home to renderers | Derives visible assets and summary values from the current snapshot. [Home model](../tui/ui/home-screen.go) and [portfolio rendering](../tui/ui/portfolio.go) |
| Watchlist → rows | [internal/watchlist/watchlist.go](../internal/watchlist/watchlist.go): sorts, retains rows by symbol, measures shared columns, dispatches row messages. |
| Row → text | [internal/watchlist/row/row.go](../internal/watchlist/row/row.go) and [internal/watchlist/row/render.go](../internal/watchlist/row/render.go): format cells and animate known price changes. |
| Portfolio → summary | [internal/summary/currency.go](../internal/summary/currency.go): `CurrencySummary` and `SetCurrencySummariesMsg` carry precomputed native totals and base-currency values. |

## 2. Startup and quote delivery

`NewModel` constructs the portfolio from watchlists and open positions. Its initial snapshot includes normalized FX pairs and indexes. Home constructs the dashboard with the same portfolio instance. Interactive startup installs the feed in `AppCtx`, starts it, then attaches the portfolio subscription after successful startup; window-size and background-color messages that arrive while the spinner is showing are stored and replayed to the model, and a zero-size window is never replayed. [Startup](../tui/ui/startup.go) and [portfolio loading](../shared/portfolio/load.go)

```mermaid
flowchart LR
    Service["Market-data service"] -->|Subscription.Updates| Portfolio["Portfolio service"]
    Portfolio -->|Observe| Home["Home event loop"]
    Portfolio -->|Observe| Dashboard["Dashboard"]
    Home --> Watchlist["Visible assets"]
    Home --> Summary["Scoped totals, FX and indexes"]
```

A watchlist switch updates priority through `SetVisibleSymbols`. A refresh that changes the symbol union replaces the subscription. The portfolio reader merges incoming updates into its snapshot, then closes the current change notification channel. Home observes the latest snapshot and arms the next wait. The dashboard observes independently. [Subscription and publication](../shared/portfolio/service.go)

| Message | Effect |
|---|---|
| `tea.WindowSizeMsg` | Resize renderers and refresh content. |
| `marketDataResult` | Startup attaches the portfolio on success or displays the startup error. |
| `portfolioChangedMsg` | Read the next available snapshot, update visible rows and totals, and wait for another change. |
| `row.FrameMsg` | Forward to watchlist/rows, refresh viewport, return animation commands; no portfolio or feed update. |
| `tea.KeyPressMsg` | Navigate, sort, toggle summary scope, scroll, edit syntax-check input or quit. |
| Child input messages | Validate edits and update virtual cursor; parser errors stay UI-owned. |

## 3. Lifecycle and safe shutdown

When the program exits, `closeSession` closes the dashboard and then the portfolio. The portfolio cancels its context, closes its subscription under lock and waits for its readers. The market-data service removes the subscription locally before closing its update channel. Both session entry points (`ui.Run` and `ui.RunWithStartup`) share `closeSession`, which also persists `~/.urphin/history.log`. Interactive startup then runs the application cleanup, which stops market data and closes the backend. [Session cleanup](../tui/ui/startup.go) and [subscription close](../internal/marketdata/subscription.go)

## 4. Native portfolio summary and cost rows

The default scope **follows the selected watchlist** (`FollowWatchlist` defaults to true); F3 toggles **whole portfolio / follow selected watchlist**. Shared symbols count once in the union. Switching lists changes only visible assets and, when following, summary scope; it does not change the lifetime subscription.

Currency grouping uses backend `Position.Ccy` first, quote `Currency.FromCurrencyCode` second, then **Unknown**. The summary keeps native values and shows a configured base-currency value in parentheses for non-base currencies. It uses configured FX pairs that include the base currency, inverting a valid reverse rate when needed. Missing or invalid rates show `N/A`; costs, day change and P&L remain native. Quote fields remain intact.

For each currency and nonzero holding quantity $q_i$, with quote price $p_i$:

| Metric | Calculation |
|---|---|
| Value | $\sum_i q_i p_i$ |
| VWAP cost / P&L | $C_V = \sum_i q_i\operatorname{VWAP}_i$; P&L is Value minus $C_V$. |
| Average cost basis / P&L | $C_A = \sum_i q_i\operatorname{AvgCost}_i$; P&L is Value minus $C_A$. |
| Day change | $\sum_i q_i\Delta p_i$; percentage uses aggregated previous-close value, not current value or an average of quote percentages. |

Backend [position calculation](../data/backend/position.go) already includes fees in **both** `VWAP` (remaining open-lot purchase-price basis) and `AvgCost` (net investment including sales). Do not add `TotalFee` again. Each cost basis has its own P&L percentage denominator; a nonpositive basis shows **N/A percentage**, while a valid absolute P&L remains available.

Availability is explicit, not a misleading zero:

- A missing, nonfinite or nonpositive held quote marks its currency's Value, Day Change and P&L unavailable; known costs stay visible. Other currencies are unaffected. Zero-share symbols create no currency group and need no quote for summary valuation.
- A missing or invalid FX rate leaves a valid native Value visible and marks only its base-currency value `N/A`.
- Invalid day-change/previous-close inputs invalidate Day Change only. Nonfinite backend costs have their own cost-unavailable flags and invalidate P&L in that currency.
- Nonempty backend/quote currencies that disagree are logged on entering the mismatch state. Valuation and P&L are unavailable until a consistent quote arrives, but the native quote and known backend costs remain visible; no implicit conversion masks the mismatch.

The summary renderer alphabetizes currencies and displays a scope heading, then **three lines per currency**: Value/Day Change, VWAP Cost/P&L, Avg Cost/P&L, followed by one shared separator. Its height is $\max(1+3N, \text{market-grid lines}) + 1$: $3N+2$ when the left panel dominates (checked at width 100), but the right-side market grid can raise it. With no positions there are zero groups: the actual output is still the heading and separator (**two lines**), not an extra “No positions” line. The layout reserves **zero summary height when `ShowSummary` is false**.

Position rows expose per-share **VWAP**, **Avg Cost**, and **Qty**. Average-cost label/value are underlined. Each cost includes an up/down glyph based on quote price minus that basis, is muted at break-even, and is neutral when quote/valuation is unavailable; finite zero/negative costs remain numeric. Summary P&L color follows the amount direction, independent of percentage sign.

The summary renderer accepts `SetCurrencySummariesMsg` with precomputed currency totals and FX rates.

## 5. Layout, widths and keys

Vertical layout is summary → one watchlist-name/sort heading → viewport → one footer line. Viewport height is $\max(0,H-\text{summaryHeight}-2-\text{diagnosticRows})$. A usable screen needs width **at least 80** and height **at least summaryHeight + 4 + diagnosticRows**, leaving two body lines. `diagnosticRows` is zero or one. Otherwise home shows a resize notice and the footer, not a scrolling summary; shortcuts still work. Before the first size message it shows `Initializing...`; zero width/height renders nothing. Watchlist switching resets scrolling to the top.

Horizontal layout remains component-owned:

- Watchlist measures maximum display widths over its visible assets on replacement, partial updates and resize, then sends `row.SetCellWidthsMsg`. Measurements include actual quote/change text, both costs, quantity, weight and position labels—not a fixed quote-width estimate.
- Base rows have name, market-state and quote cells. Positions/fundamentals add fixed-width cells with `VisibleMinWidth` thresholds; optional columns disappear as space shrinks and flexible cells take remaining space. Extended position labels and their values share a threshold, so dual-cost values are not left unlabeled.
- Rows use `grid.Cell` definitions, but **`renderCells` replaces term-grid's byte-slicing renderer** for row output. It filters hidden cells, distributes flexible width, aligns/pads by display columns, and ANSI-safely truncates cells and final lines. Names are display-truncated to `WidthName` (20 columns) without mutating the asset's original `Name`; labels, styling and UTF-8 remain intact.
- Base rows are two lines; visible VWAP/Avg Cost/Qty cells can make them three. Exchange tags and separators each add a line. The watchlist renders all rows; the viewport clips and scrolls them. Native summary lines narrow by dropping percentages, shortening labels, then safe truncation.
- Rows are retained **by symbol**, not screen index, across sorting/replacement. A changed known price can flash its changed suffix via 50 ms `row.FrameMsg` commands. The watchlist dispatches frames and only the matching row ID advances. Missing-to-known quotes do not flash; unchanged-price valuation updates retain pending frames. Quote delivery needs no animation timer to become visible.

The footer keeps exit help on the left and a syntax-only command input on the right when width allows. Input is checked live for parser syntax and command registration; command keywords auto-case to uppercase, argument case stays as typed, and valid text uses the theme gain color. Errors appear on one diagnostic row above the footer. EOF errors can show a fully valid typed prefix with an error prompt. Enter adds nonempty input to `~/.urphin/history.log`, parses it, and dispatches it through the command registry. Returned command errors appear in the diagnostic row; the input stays visible. Tab accepts the current suggestion — a matching command name or the best history line for the typed prefix — and with an empty input it opens quick jump from the visible watchlist. The diagnostic row reduces viewport height. Letter keys edit input; half-page viewport letter bindings remain disabled.

| Key | Action |
|---|---|
| Tab | Accept the current suggestion (command name, then history line); with an empty input, open quick jump from the visible watchlist. |
| Ctrl+Tab | Previous watchlist. |
| Shift+Tab | Next watchlist. |
| F2 | Cycle ticker → value → change → user sort (`alpha` aliases ticker). |
| F3 | Toggle whole-portfolio / follow-watchlist summary scope. |
| F10 / Ctrl+C / Ctrl+D | Cancel session waits and quit. |
| Up / Down, Page Up / Page Down | Scroll viewport. |
| Home / End | Edit command input. |
| Ctrl+Home / Ctrl+End | Jump watchlist to top / bottom. |
| F4 | Open the watchlist filter when no command result is active. |
| Left / Right, editing shortcuts, printable text | Edit syntax-check input. |
| Enter | Save nonempty input to history, then dispatch syntax-valid input. Keep input visible and show returned errors. |
| Escape | Clear input and diagnostic. |

The quick-jump popup uses the ticker filter's themed input and button styles. Type a watchlist name for case-insensitive validation and prefix suggestions. Tab first completes a suggestion, then advances focus through the watchlist buttons in their existing order; Shift+Tab moves focus backward. Up/Down or Ctrl+P/Ctrl+N cycle input suggestions. Enter, Ctrl+J, or Ctrl+Enter selects the exact name in the input or the focused button and closes the popup. Invalid or ambiguous input stays open with an error. Every watchlist remains available while typing. Page Up/Page Down scroll the buttons; keyboard focus also scrolls into view. Escape cancels, and both selection and cancellation preserve the footer command. The popup follows terminal resizes and closes when watchlist membership changes.

Sort and summary-scope changes are written back to `app.Settings` and persisted to the settings file when the application exits (`SaveSettings`); the next session starts with them. Rendering settings (`ShowSummary`, `ShowPositions`, exchange/fundamental extras, separators, styles) are honored. Home reads FX rates from the portfolio snapshot when refreshing base values.

## 6. Embedding or supplying a custom feed

- To embed the whole UI, supply a backend, settings and styles in `setup.AppCtx`, start the service and call `ui.Run(ctx, app, marketData)`. The caller owns feed and backend cleanup. [UI entry point](../tui/ui/home-screen.go)
- To consume the same data from a custom view, observe the portfolio snapshot and wait on its change channel. [Dashboard observer](../tui/dashboard/service.go)
- **Rendering only:** feed derived `c.Asset` snapshots into `watchlist.SetAssetsMsg`; `UpdateAssetsMsg` updates displayed symbols only and ignores others. Supply both per-share costs and availability flags. Feed precomputed `CurrencySummary` values into `SetCurrencySummariesMsg`. Child `Update` methods return a child pointer plus `tea.Cmd`, and child `View()` returns a string; the host composes them, forwards resize/frame messages, runs returned commands, and owns clipping. They are not standalone v2 root models. The rendering packages are `internal`, so reuse them within this module or deliberately relocate/export them.
- An equity feed implements `mktfeed.MktDataFeed`. The service binds its update channel through `SetQuoteUpdates` when registering the feed. Consumers close their `Subscription` to detach. [Feed contract](../internal/marketdata/mktfeed/mktfeed.go)

## 7. Tests and recommended checks

| Tests | Coverage to consult |
|---|---|
| [UI startup tests](../tui/ui/startup_test.go) and [portfolio tests](../shared/portfolio/service_test.go) | Deferred subscription, shared Home and dashboard snapshots, refresh and quote merging. |
| [tui/ui/home_screen_test.go](../tui/ui/home_screen_test.go) | Deduplicated backend loads, quote ownership/offscreen cache, no navigation subscription, reserved letters, sort, scrolling, resize/summary reservation, footer and frame dispatch. |
| [tui/ui/portfolio_test.go](../tui/ui/portfolio_test.go) | Native totals, fees once, both P&L bases, previous-close day denominator, scoped/shared symbols, missing quotes, currency precedence/mismatch recovery, nonfinite inputs and native weights. |
| [internal/summary/currency_test.go](../internal/summary/currency_test.go) | Currency ordering, $3N+2$ height including empty scope, N/A flags/percentages, profit color, average-cost underline, narrowing, ANSI/UTF-8 safety and legacy switching. |
| [internal/watchlist/watchlist_test.go](../internal/watchlist/watchlist_test.go) | Shared widths/labels, symbol-stable rows, sparse updates, sorting and quote recovery. |
| [internal/watchlist/row/row_test.go](../internal/watchlist/row/row_test.go) | Dual-cost colors/labels, unavailable values, flash frames, label/value visibility, safe cell layout and unchanged source names. |
| [internal/watchlist/sorter/sorter_test.go](../internal/watchlist/sorter/sorter_test.go) and [internal/watchlist/util/format_test.go](../internal/watchlist/util/format_test.go) | Ticker alias/stable sorts and zero/negative/small cost formatting. |
| [tui/setup/setup_test.go](../tui/setup/setup_test.go) | Tagged configuration/settings loading and default-file behavior. |

Recommended focused check: `go test ./tui/ui ./internal/summary ./internal/watchlist/... ./tui/setup`.

For `go test ./...`, first generate the public parser: run `./antlr_generate.sh public` in a Bash-compatible shell with ANTLR 4 and Java installed, or use `make antlr-public` (`make public` also generates before building). Generated Go parser files are not committed. See [antlr_generate.sh](../antlr_generate.sh), [Makefile](../Makefile) and [README.md](../README.md) for prerequisites; full-suite failures from missing parser generation are not UI failures.
