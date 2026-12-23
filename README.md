# urphin

[![Go build](https://github.com/murphytalk/urphin/actions/workflows/go.yml/badge.svg)](https://github.com/murphytalk/urphin/actions/workflows/go.yml)

A handcrafted personal finance dashboard with a terminal UI, featuring

- Fundalmental data and delayed market data from Yahoo Finance 
- Merged with real time market data from supported market data adapter (Alpaca by default)
- Multiple watchlists/portfolios
- Extendable command system

<insert a breif intrudction to the actor model and market data mechanis, with link to docs>

## The TUI

### Switch between watchlists

![Switch Watchlist](screencast/US-JP-Shift.gif)

### Ticker tilter in watchlist

![Swtich filter](screencast/Filter.gif)

### Sort and summary 

Summary shows the total value , cost and profit, it can switch between two summary modes

- Follow visible watchlist
- All watchlists (total portfolio)

![Summary](screencast/Sum.gif)

### Commands

<insert here: brerif intrudction of the command system , grammar driven dynamic error detection and help message>

![TUI command](screencast/cmd-tui.gif)

In command line mode, command outputs json payload, which can be incooperated into other workflow.

![command](screencast/cmd.gif)

## Dashboard

Command `G` starts a web based dashboard.


![G](screencast/G.gif)

![Dashboard](screencast/dashboard.gif)

## Build

### Prerequisites

| Tool | Version | Why |
| --- | --- | --- |
| Go | see `go.mod` | builds the binary |
| ANTLR | 4.13.x | generates the command parser |
| JDK | 11+ | runs ANTLR |

Generated parser code is **not** committed (`**/generated/` is gitignored), so a fresh
checkout cannot compile it until ANTLR has run. Every `make` build target regenerates
first; a bare `go build` fails on the missing `tui/commands/antlr/generated` package.
Run `make antlr-public` once, or just use the `make` targets.

The Go side needs `github.com/antlr4-go/antlr/v4`, which `go mod` fetches on its own.
Keep the tool and the runtime on the same ANTLR minor version (tool 4.13.x, runtime
v4.13.1 in `go.mod`).

### Installing ANTLR

Install it per the official guide: <https://github.com/antlr/antlr4/blob/master/doc/getting-started.md>
You need an `antlr4` command (4.13.x) on `PATH` and a JDK.
When `JAVA_HOME/bin/java` exists, generation uses it. Otherwise generation warns and uses `java` from `PATH`.

Parser generation reads the ANTLR grammar AST to create command usage hints for
the selected build. When `java-config` is unavailable, set `ANTLR_TOOL_CLASSPATH` to a complete
ANTLR 4.13.x tool classpath, including its dependencies:

```sh
ANTLR_TOOL_CLASSPATH=/path/to/antlr-tool-classpath make public
```

Usage entries follow command rules reachable from the grammar's `cmd` dispatch.
New argument labels need a display-name entry in `tui/commands/extract.go`'s
`labelKeys`; `make check` verifies that generated labels resolve. The Java renderer
handles the grammar AST forms currently in use and fails generation on unsupported
forms; extend it when a grammar adds one.

To use a different launcher, set `ANTLR` to a single executable — the script quotes it,
so wrap a multi-word command in a script:

```sh
ANTLR=/opt/antlr/bin/antlr4 make public
```

### Targets

```sh
make              # check + build (default)
make public       # regenerate the parser, build build/urphin
make check        # gofmt check, go test, go vet
make antlr-public # regenerate the parser only
```

`go vet` and `gofmt` skip `*/generated/*`: ANTLR output trips `unreachable code`
warnings and is not meant to be edited or reformatted.

## Extension

See [theme configuration and import](./docs/themes.md) for color roles, theme
selection, ANSI support and Base16 importing.

The optional `extension/` submodule adds commands and data backends. It lives in a
separate private repository, so public checkouts build the public version. With access to
the submodule, build the extension version using `make extension`.

Commands implement the shared `Command` interface and are added through `Register`; the
extension build calls this from its build-tagged registration hook. Extended data
backends use a similar build-tagged hook to delegate connections to the extension package.
See [the command registry](./tui/commands/registry/registry.go),
[command registration](./tui/commands/reg_extension.go), and
[data backend hook](./data/data_extension.go).

## Credits

- [ticker](https://github.com/achannarasappa/ticker)
  - Watch list layout and display is inspired by ticker, but the color theme is completedly rewritten and much more sophisticated, see [themes doc](docs/themes.md) for details.
  - The raw Yahoo Finance API access implementation is kept, but its price monitor mechanism is completed replaced by a market feed system, see [how market data is wired to UI](docs/ui-msg-flow.md) for details.
