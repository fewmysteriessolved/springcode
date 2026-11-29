# springcode

A terminal coding agent written in Go with a Charm (Bubble Tea) UI. It is a
rewrite of [opencode](https://github.com/sst/opencode) (MIT) and reads
opencode's config files, so an existing setup works as is.

<!-- screenshot: taken against the mock server, as in lmodels -->
_Screenshot: to be added._

## Install

```sh
go build -o spring ./cmd/spring && ln -sf "$PWD/spring" ~/.local/bin/spring
```

## Use

```sh
spring                         # open the TUI in the current directory
spring -m provider/model       # pick a model for this run
spring -c                      # continue the newest session for this directory
spring -s ID                   # open a session by ID
spring --print "your prompt"   # one turn, no TUI
```

`--print` writes the answer to stdout and one line per tool call
(`<name>  <title>`) to stderr. Anything that would ask for permission is
denied. Exit codes: 0 success, 1 runtime or provider error, 2 config error.

## Keys

| Key | Action |
| --- | --- |
| `enter` | send the message |
| `shift+enter` / `alt+enter` | new line |
| `ctrl+c` | stop the running turn; quit when idle |
| `pgup` / `pgdn` | scroll the chat |
| `ctrl+o` | model picker |
| `ctrl+s` | session list |
| `y` / `a` / `n` | permission dialog: allow once / allow always this session / deny |

## Config files

springcode reads opencode's config files and its own `springcode.jsonc`, which
uses exactly the same syntax (JSONC, `{env:VAR}`, `model`, `providers`/`provider`,
`mcp`, `permission`, `keybinds`) plus springcode's UI keys. Later files win and
maps merge key by key. `configSource` picks which files are read:

| `configSource` | Order |
| --- | --- |
| `both` (default) | global opencode, global springcode, project `opencode.json(c)`, project `springcode.json(c)` |
| `opencode` | global opencode, project `opencode.json(c)`; springcode files supply only the UI keys and `configSource` |
| `springcode` | global springcode, project `springcode.json(c)`; opencode files are not read |

- The global opencode file is `$OPENCODE_CONFIG`, else `~/.config/opencode/opencode.jsonc` (or `opencode.json`).
- The global springcode file is `$SPRINGCODE_CONFIG`, else `~/.config/springcode/springcode.jsonc`.
- `configSource` is read only from the global springcode file. Any other value than
  `both`, `opencode` or `springcode` is a config error (exit 2).
- `spring --config-source both|opencode|springcode` overrides the file value for one run.

Only OpenAI-compatible providers are supported for now. Sessions and file
snapshots live under `$XDG_DATA_HOME/springcode` (default
`~/.local/share/springcode`).

### springcode.jsonc

```jsonc
{
  "configSource": "both",                      // both | opencode | springcode
  "model": "local/qwen",
  "providers": {
    "local": {
      "package": "@ai-sdk/openai-compatible",
      "settings": { "baseURL": "http://localhost:8080/v1", "apiKey": "{env:LOCAL_API_KEY}" },
      "models": { "qwen": { "limit": { "context": 32768 } } }
    }
  },
  "sidebar": {
    "sections": ["logo", "session", "model", "context", "files"], // order of sidebar sections
    "minWidth": 100                            // hide the sidebar below this width
  },
  "statusbar": { "hidden": false }
}
```

The default sidebar starts with the `logo` section (a gradient SPRING banner,
no heading; it falls back to the word `spring` when the sidebar is narrower
than 29 columns) and a `session` section (session title and working
directory, with `~` for `$HOME`). The whole UI uses a warm palette: orange
accent, coffee borders, honey highlights and sienna user bars. The colours
live in `internal/ui/palette`.

## Adding a sidebar section

Add one file to `internal/ui/sections` and register the section in `init()`:

```go
type clock struct{}

func (clock) ID() string    { return "clock" }
func (clock) Title() string { return "Clock" }
func (clock) View(s panel.State, width int) string {
	return time.Now().Format("15:04")
}

func init() { panel.RegisterSection(clock{}) }
```

Then list its ID in `sidebar.sections` in `springcode.jsonc`, for example
`["logo", "session", "model", "clock", "context", "files"]`.

## Baseline

First-request tokens: _to be measured on first real run_

## Credits

Prompts and tool descriptions come from opencode (MIT). See
`prompts/CREDITS.md`.
