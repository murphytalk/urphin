# urphin

[![Go build](https://github.com/murphytalk/urphin/actions/workflows/go.yml/badge.svg)](https://github.com/murphytalk/urphin/actions/workflows/go.yml)

A handcrafted personal finance dashboard with a terminal UI.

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

## Portfolio trade plans

Configure `NEXT` and `REBALANCE` under `app` in the YAML file passed with `--config`.

```yaml
app:
  google:
    service-account-file: ~/.google-credentials/service-account.json
    portfolio-sheet-id: 'replace-with-spreadsheet-id'
```

The spreadsheet ID is the text between `/d/` and the next slash in its URL.
Share the spreadsheet with the service account's `client_email` as a Viewer.
Urphin reads the single JSON key when either command reads the sheet and requests
read-only Sheets access. The key path can be absolute, start with `~/`, or
be relative to the config file.

Run `NEXT` in the TUI or `urphin -C 'NEXT 1000 200 NO'` for JSON.
`NEXT` reads portfolio targets and additional values from the `REBALANCE`
named range. It uses holdings across all brokers from the configured data
backend and falls back to sheet shares if a holdings lookup fails. Use USD
quotes for this USD budget.

The defaults are a $2,500 budget, a $500 overspend cap, and force spend enabled.
The actual overspend allowance is the smaller of the dollar cap and 10% of
the budget. Set `OVERSPEND` to override that fraction. Use `NEXT NO` to stop
the remainder pass when another purchase would fail to improve allocation.
`NEXT` reports suggested purchases without placing orders.

Run `REBALANCE` in the TUI or `urphin -C 'REBALANCE 10 500'` for JSON.
Both plans sell overweight positions to fund buys. The fractional strategy
uses sell proceeds. The whole-share strategy can add up to 10% of proceeds
or $500 by default, whichever is smaller. Both strategies cap buy budgets
at the total shortfall and skip positions within 0.5 percentage points of target.

## Credits

- [ticker](https://github.com/achannarasappa/ticker)
  - The Yahoo Finance and CoinBase market data implementation, with changes to wire with my own market data framework.
  - Watch list layout and display is also inspired by ticker, but the color theme is completedly rewritten and much more sophisticated, see [themes doc](docs/themes.md) for details.
