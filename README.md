# urphin

[![Go build](https://github.com/murphytalk/urphin/actions/workflows/go.yml/badge.svg)](https://github.com/murphytalk/urphin/actions/workflows/go.yml)

A handcrafted personal finance dashboard TUI for tracking positions across
multiple watchlists and portfolios. It combines portfolio data from a configured
backend with Yahoo Finance fundamentals and market data, plus supported live data
adapters such as Alpaca.

## Features

- Multiple watchlists and portfolio summaries
- Native-currency valuation, VWAP, average cost, profit, and loss
- Yahoo Finance fundamentals and delayed quotes
- Live market-data adapters
- Grammar-driven terminal commands
- Command name and history autocompletion
- JSON output for one-shot commands
- Web dashboard for the portfolio
- Public and extension builds
- Customizable terminal themes

## Screenshots

### Watchlists

Switch between watchlists with `Ctrl+Tab` or `Shift+Tab`.

![Switch watchlist](screencast/US-JP-Shift.gif)

### Filtering

Filter a watchlist by ticker.

![Switch filter](screencast/Filter.gif)

### Sorting and summary

Press `F2` to cycle through ticker, value, change, and user sorting. Press `F3`
to switch the summary between the selected watchlist and the entire portfolio.

![Summary](screencast/Sum.gif)

### Commands

Enter commands in the terminal footer. The parser validates command syntax and
arguments while text is being edited, reports errors in place, provides command
and history suggestions, and dispatches valid commands through the command registry.
Press `Tab` to autocomplete a command name or a matching history entry.

![TUI command](screencast/cmd-tui.gif)

Use `-C` to run a command once and print its JSON result. This output can be
consumed by scripts and other workflows.

![Command](screencast/cmd.gif)

## Quick Start

1. Install the build prerequisites.
2. Create or obtain a configuration file at `~/.urphin/urphin.yaml`.
3. Generate the public parser and build the binary:

```sh
make public
```

4. Start the terminal UI:

```sh
./build/urphin
```

Use `-config` to select a different configuration file:

```sh
./build/urphin -config /path/to/urphin.yaml
```

## Configuration

Urphin loads configuration from `~/.urphin/urphin.yaml` by default. The file
must exist. Public builds support the file data backend. An optional private
extension can add PostgreSQL, Google Sheets, and additional market-data feeds.

For the file backend, set `databackend` to `file` and provide `app.cache`.
The cache file stores market-data snapshots. See
[`file-data-backend-sample.yaml`](file-data-backend-sample.yaml) for a sample
portfolio and watchlist format.

The market-data feed is configured with `app.mkt-data-feed`. The supported public
values depend on the selected build. Yahoo Finance is available as `yahoo`, and
Alpaca is available when it is configured and supported.

```yaml
app:
  databackend: file
  cache: /absolute/path/to/cache.json
  mkt-data-feed: yahoo
  web-port: 3000
  fx-pairs:
    - USDJPY
  index:
    - ^GSPC

alpaca:
  key: YOUR_API_KEY
  secret: YOUR_API_SECRET
```

Keep credentials outside source control. Use environment-specific configuration
files when needed.

## Command Line

List available themes:

```sh
./build/urphin -list-themes
```

Import a Base16 theme:

```sh
./build/urphin -import-theme /path/to/theme.yaml
```

Select a theme or market-data feed for one run:

```sh
./build/urphin -theme dark
./build/urphin -m alpaca
```

Run a command once and exit:

```sh
./build/urphin -C 'WATCH'
./build/urphin -C 'TX B1 AAPL'
./build/urphin -C 'POS'
```

Most commands print JSON in one-shot mode. Mutation commands are intended for
interactive TUI use.

## Dashboard

Press `G` in the TUI to start the web dashboard. Urphin prints the dashboard URL
in the command result area.

![Dashboard command](screencast/G.gif)

![Dashboard](screencast/dashboard.gif)

## Market Data

Yahoo supplies fundamental metadata and fallback price data. Registered live
feeds take ownership of symbols when they stream usable prices. Yahoo polling
continues for symbols that are not covered by a live feed.

Providers reconcile subscriptions through a shared service. Provider capacity,
watchlist priority, quote revisions, stale-update rejection, caching, and
shutdown behavior are covered in the design documents:

- [Market-data actor model](docs/marketdata-actor-model.md)
- [UI message flow](docs/ui-msg-flow.md)
- [Market-data wiring review](docs/marketdata-wiring-review.md)

## Build

### Prerequisites

| Tool | Version | Purpose |
| --- | --- | --- |
| Go | See `go.mod` | Build the application |
| ANTLR | 4.13.x | Generate the command parser |
| JDK | 11 or newer | Run ANTLR |
| Node.js and npm | Recent LTS | Build the Tailwind dashboard stylesheet |

The generated parser code is not committed. A fresh checkout cannot compile
until ANTLR has generated `tui/commands/antlr/generated`. A bare `go build`
fails on the missing package. Use a `make` target or run
`make antlr-public` before building directly.

The Go runtime dependency is `github.com/antlr4-go/antlr/v4`. Keep the ANTLR
tool and Go runtime on the same minor version. The project currently uses
ANTLR 4.13.x for the tool and v4.13.1 for the runtime.

### Install ANTLR

Follow the
[official ANTLR getting-started guide](https://github.com/antlr/antlr4/blob/master/doc/getting-started.md).
Install `antlr4` 4.13.x on `PATH` and install a JDK.

Generation uses `JAVA_HOME/bin/java` when available. Otherwise, it uses `java`
from `PATH`.

When `java-config` is unavailable, set `ANTLR_TOOL_CLASSPATH` to a complete
ANTLR 4.13.x tool classpath, including dependencies:

```sh
ANTLR_TOOL_CLASSPATH=/path/to/antlr-tool-classpath make public
```

Parser generation reads the ANTLR grammar to create command usage hints for
the selected build. Usage entries follow command rules reachable from the
`cmd` dispatch rule. Add display-name entries for new argument labels in
`tui/commands/extract.go`'s `labelKeys`; `make check` verifies that generated
labels resolve.

The Java renderer supports the grammar AST forms currently in use and fails
generation for unsupported forms. Add support to the renderer before extending
the grammar with a new form.

To use a custom launcher, set `ANTLR` to one executable. If the launcher
requires multiple arguments, put it in a script:

```sh
ANTLR=/opt/antlr/bin/antlr4 make public
```

### Make Targets

```sh
make              # Run checks and build the public binary
make public       # Generate the parser and build build/urphin
make check        # Run formatting checks, tests, and vet
make test         # Run public tests and extension tests when available
make antlr-public # Generate the public parser only
make extension    # Build the extension binary
```

`gofmt` and `go vet` skip `*/generated/*`. ANTLR-generated files can trigger
unreachable-code warnings and are not intended for manual editing or formatting.

## Extension

The optional `extension/` submodule adds private commands and data backends.
Public checkouts do not require it and build the public binary. A checkout with
access to the submodule can build the extension binary:

```sh
make extension
```

Commands implement the shared `Command` interface and register through a
build-tagged hook. Extension data backends use a similar build-tagged hook.

See:

- [Command registry](tui/commands/registry/registry.go)
- [Public command registration](tui/commands/reg.go)
- [Extension command registration](tui/commands/reg_extension.go)
- [Public data backend](data/data_no_extension.go)
- [Extension data backend](data/data_extension.go)
- [Theme configuration and import](docs/themes.md)

## Development

Run the public and extension builds after changing shared code or command
registration:

```sh
make public
make extension
```

Run the standard checks before submitting changes:

```sh
make check
```

## Credits

- [Ticker](https://github.com/achannarasappa/ticker)
  - Urphin's watchlist layout and display draw inspiration from Ticker.
  - The terminal color theme is separately implemented and supports configurable
    themes. See [Themes](docs/themes.md).
  - Yahoo Finance API access is retained, while the original price-monitor
    mechanism has been replaced by the market-data feed system. See
    [UI message flow](docs/ui-msg-flow.md).
