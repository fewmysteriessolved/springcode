# springcode Phase 1 (Core) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a usable `spring` terminal coding agent. It reads the owner's opencode config, talks to OpenAI-compatible providers with streaming and tool calls, edits code through approved tools, and shows layout A: chat on the left, and a sidebar with model, context breakdown and modified files, plus a bottom bar.

**Architecture:** A single Go binary.
- `internal/agent` runs the loop in a goroutine and sends typed events over a channel. It has no UI code.
- `internal/ui` is a Bubble Tea program that turns those events into the chat, sidebar and status bar.
- Providers, tools, sessions and the snapshot tracker are separate packages behind small interfaces, so phases 2–4 can extend them without rewrites.

**Tech Stack:**
- Go 1.27.4, module `github.com/fewmysteriessolved/springcode`.
- Charm libraries at the same versions `lmodels` uses: `bubbletea v1.3.10`, `bubbles v1.0.0`, `lipgloss v1.1.0`, plus `glamour` for markdown.
- `github.com/tailscale/hujson` for JSONC.
- `gopkg.in/yaml.v3` for agent front matter, which phase 2 needs. Don't add it yet.
- The `git` CLI, used for snapshots.
- The standard library for everything else.

**Spec:** `docs/superpowers/specs/2026-11-29-springcode-design.md`

**Reference:** a read-only clone of opencode at `~/Documents/visual_code/opencode-ref`.
- Tool schemas: `packages/core/src/tool/plugin/{read,write,edit,glob,grep,shell}.ts`.
- Base system prompt: `packages/core/src/session/runner/prompt/system.txt`.
- opencode is MIT-licensed. Ported prompt text must carry the credit line `Adapted from opencode (MIT, github.com/sst/opencode).` in `prompts/CREDITS.md`.

## Global Constraints

- Binary name `spring`. Repo `~/Documents/visual_code/springcode`.
- Don't copy code from Crush (Charm's agent). You may read the archived `opencode-ai/opencode`.
- Read the opencode config unchanged:
  - Global `~/.config/opencode/opencode.jsonc` (or `.json`), merged with project `./opencode.json` / `./opencode.jsonc`. Project values win.
  - `$OPENCODE_CONFIG`, if set, replaces the global path.
- Both provider shapes must parse:
  - v2: `providers.<id>.{name, env[], package, settings.{baseURL, apiKey}, models.<name>.{modelID, limit.context?}}`
  - v1: `provider.<id>.{name, npm, options.{baseURL, apiKey}, models.<name>.{id?, name?, limit.context?}}`
- `{env:VAR}` in any string value is replaced with the value of the environment variable, or `""` if it isn't set.
- A model is referenced as `providerID/modelName`. The default model is the top-level `model` key.
- springcode-only settings live in `~/.config/springcode/springcode.jsonc`: `sidebar.sections` (ordered list), `sidebar.minWidth` (default `100`), `statusbar.hidden` (default `false`). A missing file means defaults.
- Provider protocol: OpenAI chat completions with `stream: true`, `stream_options.include_usage: true` and `tools`. A provider whose `package`/`npm` isn't OpenAI-compatible is listed but greyed out as "not supported yet". It must not crash the app.
- Tool names and input fields match opencode:
  - `read{path, offset?, limit?}`
  - `write{path, content}`
  - `edit{path, oldString, newString, replaceAll?}`
  - `glob{pattern, path?, limit?}`
  - `grep{pattern, path?, include?, literal?, caseSensitive?, limit?}`
  - `shell{command, workdir?, timeout?}`
  - `list{path?}`
- Every system prompt and tool description is a `.txt` file in `prompts/`, embedded with `//go:embed`. No prompt text may sit in Go string literals.
- Nothing may be sent to the model that the context breakdown doesn't count.
- Never unload models. Loading models is phase 2. Phase 1 uses whatever is already loaded.
- HTTP 530 and HTML error pages are reduced to a single line, as `lmodels` does: `Cloudflare tunnel error (530): server unreachable`.
- Colours are the `lmodels` palette: violet `#6B50FF`, deep `#4A30D9`, pink `#FF80E3`, magenta `#B84FF6`, teal `#45F7F5`, cream `#FFFDF5`, ink `#181736`, yellow `#FFD866`, dim `#8C86B8`, red `#FF5F87`. Additions are shown in teal, removals in red.
- Data goes in `~/.local/share/springcode/`, with sessions in `sessions/` and snapshots in `snapshot/`. `$XDG_DATA_HOME` overrides this location.

## Review Focus

1. **The server drops mid-stream** (tunnel 530, connection reset, ctrl+c). The partial assistant text is kept and marked `[interrupted]`, the session stays usable, and nothing hangs. Tests: Task 2, `TestStreamDropMidway`. Task 7, `TestLoopCancelKeepsPartial`.
2. **The model's context window is unknown** (no `limit.context` in config, and LM Studio's endpoint is unreachable or the provider isn't LM Studio). The meter shows `18.4k / ?` with no percentage, and nothing divides by zero. Test: Task 3, `TestWindowUnknown`.
3. **Huge tool output** (`shell` printing MBs, `read` of a minified file). Output is capped before it enters the conversation, using opencode's limits: 2000 lines and 50 KB, with a truncation notice. Tests: Task 4, `TestShellOutputCapped` and `TestReadLongLineCapped`.
4. **An `edit` whose `oldString` matches zero or several times, or a file with CRLF line endings.** The model gets a clear error with a hint, and CRLF is matched and preserved. Tests: Task 4, `TestEditNotUnique`, `TestEditCRLF`, `TestEditMissHint`.
5. **The terminal is resized below `sidebar.minWidth` mid-session, or a config file is malformed** (trailing commas, comments, bad JSON). The sidebar hides and the chat fills the width. Bad config gives one line naming the file and line, and the app exits with code 2. Tests: Task 9, `TestSidebarAutoHide`. Task 1, `TestConfigSyntaxError`.

---

## File structure

```
springcode/
  cmd/spring/main.go                 flags, wiring, exit codes
  internal/config/config.go          opencode config: types, load, merge, env substitution
  internal/config/spring.go          springcode.jsonc settings
  internal/provider/provider.go      Provider interface, Message/ToolCall/Event types
  internal/provider/openai.go        OpenAI-compatible streaming client
  internal/provider/errors.go        one-line HTTP error reduction
  internal/tokens/tokens.go          estimator, Breakdown, window lookup
  internal/tool/tool.go              Tool interface, Registry, Result capping
  internal/tool/{read,write,edit,glob,grep,list,shell}.go
  internal/permission/permission.go  ask/allow/deny rules from config
  internal/snapshot/snapshot.go      shadow-git tracker, per-file +/- stats, file diff
  internal/session/session.go        JSONL session store
  internal/agent/agent.go            loop, events, cancellation
  internal/ui/theme.go               palette and styles
  internal/ui/app.go                 root model, layout, key handling
  internal/ui/chat.go                message list, inline diffs, collapsed tool rows
  internal/ui/input.go               textarea
  internal/ui/sidebar.go             Section interface and registry
  internal/ui/sections/{model,context,files}.go
  internal/ui/statusbar.go           Item interface and registry
  internal/ui/dialogs.go             permission dialog, model picker, session list
  prompts/system.txt, prompts/tools/*.txt, prompts/CREDITS.md, prompts/embed.go
  internal/testutil/mockserver.go    scripted OpenAI-compatible SSE server
  README.md
```

---

### Task 1: Scaffold and config loading

**Files:**
- Create: `go.mod`, `.gitignore` (`/spring`), `internal/config/config.go`, `internal/config/spring.go`
- Test: `internal/config/config_test.go`, `internal/config/testdata/{v2.jsonc,v1.json,project.json,bad.jsonc}`

**Interfaces:**
- Produces:
  - `type Config struct { Model string; Providers map[string]Provider; MCP map[string]MCPServer; Permission map[string]string; Keybinds map[string]string }`
  - `type Provider struct { ID, Name, BaseURL, APIKey, Package string; Supported bool; Models map[string]Model }`
  - `type Model struct { Name, ModelID string; Context int }`. `Context` is 0 when unknown.
  - `type MCPServer struct { Type string; Command []string; Cwd string; URL string; Disabled bool }`. Parsed and kept, not used until phase 3.
  - `func Load(globalPath, projectDir string) (*Config, error)`
  - `func DefaultGlobalPath() string`
  - `func (c *Config) Resolve(ref string) (Provider, Model, error)`. `ref` is `"provider/model"`.
  - `type SyntaxError struct { File string; Line int; Msg string }`. Its message is `"<file>:<line>: <msg>"`.
  - `type Spring struct { SidebarSections []string; SidebarMinWidth int; StatusbarHidden bool }` and `func LoadSpring(path string) (Spring, error)`. Default sections: `["model","context","files"]`.

Steps:

- [ ] **Step 1: Write the testdata files.**
  - `v2.jsonc` is a copy of the owner's config shape: comments, a trailing comma, provider `lmonster` with `settings.apiKey: "{env:LMONSTER_API_KEY}"`, models `muse-glimmer` → `meta/muse-glimmer`, and `unsloth-qwen3.8-27b` with `limit.context: 32768`. Its `model` is `lmonster/unsloth-qwen3.8-27b`.
  - `v1.json` has `provider.openrouter` with `npm: "@ai-sdk/openai-compatible"`, `options.baseURL: "https://openrouter.ai/api/v1"`, and model `qwen/qwen3-coder`. It also has `provider.claude` with `npm: "@ai-sdk/anthropic"`.
  - `project.json` sets `model: "openrouter/qwen/qwen3-coder"` and has `mcp.servers.hexstrike-ai` with `disabled: true`.
  - `bad.jsonc` has an unclosed brace on line 4.
- [ ] **Step 2: Write the failing tests.**
  - `TestLoadV2`: with `LMONSTER_API_KEY=k1` set, `cfg.Providers["lmonster"].APIKey == "k1"`, `BaseURL == "https://lmonster.iawiki.org/v1"`, `Supported == true`, and `Models["unsloth-qwen3.8-27b"].Context == 32768`.
  - `TestLoadV1`: `Providers["openrouter"].Supported == true`, and `Providers["claude"].Supported == false`.
  - `TestProjectOverrides`: global `v2.jsonc` plus project dir with `project.json` gives `cfg.Model == "openrouter/qwen/qwen3-coder"`, and `cfg.MCP["hexstrike-ai"].Disabled == true`.
  - `TestResolve`: `Resolve("lmonster/muse-glimmer")` returns `ModelID == "meta/muse-glimmer"`. `Resolve("openrouter/qwen/qwen3-coder")` splits only on the **first** `/`. `Resolve("nope/x")` returns an error containing `unknown provider "nope"`.
  - `TestEnvMissing`: with `LMONSTER_API_KEY` unset, `APIKey == ""` and there is no error.
  - `TestConfigSyntaxError`: `Load` on `bad.jsonc` returns a `*SyntaxError` with `Line == 4` and `File` ending in `bad.jsonc`.
  - `TestLoadSpringDefaults`: a missing path gives sections `["model","context","files"]`, `SidebarMinWidth == 100`, and `StatusbarHidden == false`.
- [ ] **Step 3: Run `go test ./internal/config/` and confirm it fails** (packages or functions undefined).
- [ ] **Step 4: Implement it.**
  - Use `hujson.Standardize` to turn JSONC into JSON, then unmarshal into raw structs for both shapes and normalise into `Config`.
  - Substitute `{env:VAR}` recursively on the raw JSON tree before normalising.
  - A provider is `Supported` when its `package`/`npm` contains `openai-compatible` or equals `@ai-sdk/openai`.
  - For v1 models, `ModelID` is `id` if set, otherwise the model key.
  - Get the line number from hujson's error offset by counting newlines.
- [ ] **Step 5: Run `go test ./internal/config/` and confirm it passes.**
- [ ] **Step 6: Commit** with `feat(config): load opencode v1/v2 config and springcode settings`.

### Task 2: OpenAI-compatible streaming provider

**Files:**
- Create: `internal/provider/provider.go`, `internal/provider/openai.go`, `internal/provider/errors.go`, `internal/testutil/mockserver.go`
- Test: `internal/provider/openai_test.go`

**Interfaces:**
- Consumes: `config.Provider` and `config.Model` (Task 1).
- Produces:
  - `type Role string`, with the constants `System`, `User`, `Assistant` and `ToolRole`.
  - `type Message struct { Role Role; Content string; ToolCalls []ToolCall; ToolCallID string }`
  - `type ToolCall struct { ID, Name, Args string }`. `Args` is raw JSON.
  - `type ToolDef struct { Name, Description string; Schema json.RawMessage }`
  - `type Request struct { Model string; Messages []Message; Tools []ToolDef }`
  - `type EventKind int`, with the constants `TextDelta`, `ToolCallDone`, `Usage` and `Done`.
  - `type Event struct { Kind EventKind; Text string; Call ToolCall; PromptTokens, CompletionTokens int; Err error }`
  - `type Provider interface { Stream(ctx context.Context, req Request) (<-chan Event, error) }`
  - `func NewOpenAI(baseURL, apiKey string, hc *http.Client) Provider`
  - `func OneLine(code int, body []byte) string`
  - `testutil.MockServer`: `func NewMock(t *testing.T, script ...[]string) *httptest.Server`. Each script is the list of SSE `data:` payloads for one request, served in order. It also records the request bodies it received in `Requests() [][]byte`.

Steps:

- [ ] **Step 1: Write the failing tests.**
  - `TestStreamText`: the mock sends 3 content deltas `"Hel"`, `"lo"`, `"!"`, then a usage chunk `{"prompt_tokens":120,"completion_tokens":3}`, then `[DONE]`. The collected `TextDelta`s are `"Hello!"`. One `Usage` event arrives with `PromptTokens == 120`. The last event is `Done`.
  - `TestStreamToolCall`: the tool call's `function.arguments` arrives split over 3 chunks for `index:0`, with `id "c1"` and `name "read"`. Exactly one `ToolCallDone` arrives, with `Args == {"path":"a.go"}`.
  - `TestRequestBody`: the recorded request contains `"stream":true`, `"include_usage":true`, the `tools[0].function.name`, and the header `Authorization: Bearer k1`.
  - `TestHTTP530`: the server returns 530 with an HTML body. `Stream` returns an error whose text is exactly `Cloudflare tunnel error (530): server unreachable`.
  - `TestStreamDropMidway`: the server writes one delta and then closes the connection. The channel delivers `TextDelta("Hel")`, then `Done` with `Err != nil`, and then closes (the test times out after 2s).
- [ ] **Step 2: Run `go test ./internal/provider/` and confirm it fails.**
- [ ] **Step 3: Implement `Stream` and `OneLine`.**
  - Read the SSE stream with a line scanner.
  - Accumulate tool-call fragments per `index`, and emit `ToolCallDone` for all of them when `finish_reason` is set or the stream ends.
  - The goroutine closes the channel. It stops when `ctx` is cancelled.
  - `OneLine`: 530 gives the fixed text above. Otherwise, an HTML body is reduced to its `<title>`. Otherwise, use the JSON `error.message` if present. Otherwise, the first line truncated to 200 characters. The result is prefixed `HTTP <code>: `, except for 530.
- [ ] **Step 4: Run `go test ./internal/provider/` and confirm it passes.**
- [ ] **Step 5: Commit** with `feat(provider): OpenAI-compatible streaming client`.

### Task 3: Token accounting and context window

**Files:**
- Create: `internal/tokens/tokens.go`
- Test: `internal/tokens/tokens_test.go`

**Interfaces:**
- Consumes: `provider.Message` and `provider.ToolDef` (Task 2), and `config.Model` (Task 1).
- Produces:
  - `func Estimate(s string) int`. This is `ceil(len(bytes)/4)`, the same heuristic opencode uses.
  - `type Breakdown struct { System, Tools, Chat, Total int; ToolsBy map[string]int }`. `ToolsBy` keys are `"builtin"` now, and MCP server names from phase 3.
  - `func Measure(system string, tools []provider.ToolDef, toolSource func(name string) string, chat []provider.Message, serverPrompt int) Breakdown`. When `serverPrompt > 0`, the estimated parts are scaled so they add up to `serverPrompt`, and rounding error goes to `Chat`. When it is 0, `Total` is the sum of the estimates.
  - `func Window(m config.Model, lmBaseURL, apiKey string, hc *http.Client) int`. It returns `m.Context` if it is above 0. Otherwise it calls `GET <root>/api/v1/models`, where `<root>` is `lmBaseURL` without a trailing `/v1`, finds the entry whose key matches `m.ModelID`, and returns its loaded context length (`loaded_instances[0].config.context_length`, falling back to `max_context_length`). It returns 0 on any failure.
  - `func Percent(used, window int) (int, bool)`. It returns `false` when `window == 0`, and the percentage is rounded down.
  - `func Fmt(n int) string`. Below 1000 it returns the plain number (`950`). Otherwise it returns thousands with one decimal and a `k` suffix (`1100` → `1.1k`, `18400` → `18.4k`, `32768` → `32.8k`).

Steps:

- [ ] **Step 1: Write the failing tests.**
  - `TestEstimate`: `Estimate("abcdefgh") == 2`, and `Estimate("") == 0`.
  - `TestMeasureScales`: estimates of system 100, tools 300 and chat 600, with `serverPrompt` 2000, give `System 200`, `Tools 600`, `Chat 1200` and `Total 2000`.
  - `TestMeasureNoServer`: `Total` equals the sum of the estimates.
  - `TestWindowConfig`: `Model{Context: 32768}` gives 32768 without any HTTP call (use a transport that fails the test if called).
  - `TestWindowLMStudio`: a mock `/api/v1/models` in the `lmodels` fixture shape has model `meta/muse-glimmer` with `loaded_instances[0].config.context_length` 16384 and `max_context_length` 131072. The result is 16384. With `loaded_instances` empty, the result is 131072.
  - `TestFmt`: `Fmt(950) == "950"`, `Fmt(1100) == "1.1k"`, and `Fmt(32768) == "32.8k"`.
  - `TestWindowUnknown`: the server returns 404, so the result is 0, and `Percent(18400, 0)` gives `(0, false)`.
- [ ] **Step 2: Run `go test ./internal/tokens/` and confirm it fails.**
- [ ] **Step 3: Implement it.**
  - Copy the fixture JSON shape from `~/Documents/visual_code/lmodels/tui/api_test.go`.
- [ ] **Step 4: Run `go test ./internal/tokens/` and confirm it passes.**
- [ ] **Step 5: Commit** with `feat(tokens): context breakdown and window lookup`.

### Task 4: Tools, prompts and permissions

**Files:**
- Create: `internal/tool/tool.go`, the files `internal/tool/{read,write,edit,glob,grep,list,shell}.go`, `internal/permission/permission.go`, `prompts/embed.go`, `prompts/tools/{read,write,edit,glob,grep,list,shell}.txt`, `prompts/CREDITS.md`
- Test: `internal/tool/tools_test.go`, `internal/permission/permission_test.go`

**Interfaces:**
- Consumes: `provider.ToolDef` (Task 2), and `config.Config.Permission` (Task 1).
- Produces:
  - `type Context struct { Dir string; Ctx context.Context }`
  - `type Result struct { Output string; Title string; Diff string }`. `Title` is the one-line summary shown in the chat (for example `tui/api.go +24 -3`). `Diff` is a unified diff, set only by `write` and `edit`.
  - `type Tool interface { Name() string; Def() provider.ToolDef; Permission(args json.RawMessage) (action, resource string); Run(c Context, args json.RawMessage) (Result, error) }`
  - `type Registry struct{...}`, with `func NewRegistry(tools ...Tool) *Registry`, `func (r *Registry) Defs() []provider.ToolDef`, `func (r *Registry) Get(name string) (Tool, bool)` and `func (r *Registry) Source(name string) string`. `Source` returns `"builtin"` in phase 1.
  - `func Builtins() []Tool`. It returns all seven tools in a fixed order.
  - `func Cap(s string) string`. It caps output at 2000 lines or 50 KB, whichever comes first, and appends `\n[output truncated: N more lines]`.
  - `prompts.Tool(name string) string` and `prompts.System() string`.
  - `type Rules struct{...}`, with `func NewRules(cfg map[string]string) Rules` and `func (r Rules) Decide(action, resource string) string`. It returns `"allow"`, `"ask"` or `"deny"`. Defaults: `read`, `glob`, `grep` and `list` are allowed. `write`, `edit` and `shell` are asked. Config keys `edit`, `bash` (an alias for `shell`) and `write` override the defaults, as opencode's `permission` does.

Steps:

- [ ] **Step 1: Write the tool description files.**
  - Port the descriptions from `opencode-ref/packages/core/src/tool/plugin/*.ts` (and the `.txt` files next to them) into `prompts/tools/*.txt`, shortened where opencode's text is about features phase 1 lacks.
  - Write the JSON schema for each tool's input fields from the Global Constraints list, using the same field descriptions as opencode.
  - Add the MIT credit to `prompts/CREDITS.md`.
- [ ] **Step 2: Write the failing tests.** Each one runs in `t.TempDir()`.
  - `TestReadPaged`: a 3000-line file read with `offset 2990, limit 20` returns 11 lines, numbered `2990:` and so on, matching opencode's `N: text` format.
  - `TestReadLongLineCapped`: a single line of 200 KB is capped at 50 KB and includes the truncation notice.
  - `TestWriteCreates`: writes a new file, and `Result.Title == "new.txt +3 -0"`.
  - `TestEditUnique`: replacing one occurrence gives a `Diff` that contains a `-old` and a `+new` line.
  - `TestEditNotUnique`: two matches without `replaceAll` give an error containing `matches 2 times`.
  - `TestEditCRLF`: in a file with `\r\n` line endings, an `oldString` with `\n` matches, and the written file still uses `\r\n`.
  - `TestEditMissHint`: a miss gives an error that includes the closest line, numbered (opencode's hint behaviour, simplified to the best single line).
  - `TestGlob`: `**/*.go` finds 2 of 3 files and skips `.git/` and hidden files.
  - `TestGrep`: a regex finds `file:line: text`, and `literal: true` treats `a.b` literally.
  - `TestShellOutputCapped`: `seq 1 5000` returns 2000 lines plus the notice.
  - `TestShellTimeout`: `sleep 5` with `timeout 200` returns an error containing `timed out` within 1s.
  - `TestDefsMatchPrompts`: every tool's `Def().Description == prompts.Tool(name)`.
  - `TestPermissionDefaults` and `TestPermissionOverride`: `{"bash":"allow"}` makes `Decide("shell", "ls")` return `"allow"`.
- [ ] **Step 3: Run `go test ./internal/tool/ ./internal/permission/` and confirm it fails.**
- [ ] **Step 4: Implement it.**
  - `shell` runs `$SHELL -c` (falling back to `/bin/sh`) with stdout and stderr combined. The default timeout is 120000 ms.
  - `grep` uses Go's `regexp` and walks files with `filepath.WalkDir`, skipping `.git`, `node_modules` and binary files (a NUL byte in the first 8 KB).
  - Diffs come from a small Myers line diff in `internal/tool/diff.go`, with 3 lines of context. There is no new dependency.
- [ ] **Step 5: Run `go test ./internal/tool/ ./internal/permission/` and confirm it passes.**
- [ ] **Step 6: Commit** with `feat(tool): built-in tools, embedded prompts, permission rules`.

### Task 5: Snapshot tracker (modified files)

**Files:**
- Create: `internal/snapshot/snapshot.go`
- Test: `internal/snapshot/snapshot_test.go`

**Interfaces:**
- Produces:
  - `type FileStat struct { Path string; Added, Removed int }`
  - `type Tracker struct{...}`
  - `func Start(projectDir, dataDir string) (*Tracker, error)`. It creates a shadow git repo at `<dataDir>/snapshot/<sha1(projectDir)[:12]>` with `--git-dir` pointing there and `--work-tree` pointing at `projectDir`. It respects the project's `.gitignore`. It commits the starting state as the baseline.
  - `func (t *Tracker) Stats() ([]FileStat, error)`. This is `git diff --numstat` from the baseline to the working tree, including untracked files, sorted by path.
  - `func (t *Tracker) Baseline() string` returns the commit hash, which phase 4's undo will use.

Steps:

- [ ] **Step 1: Write the failing tests.**
  - `TestStatsEdit`: editing a file (adding 2 lines, changing 1) gives `[{a.go 3 1}]`.
  - `TestStatsBashChange`: a file created through `os.WriteFile`, the way `shell` would, shows up with `Removed 0`. This proves that changes made outside springcode's tools count.
  - `TestNonGitDir`: works in a temp dir that has no `.git`.
  - `TestIgnored`: files matched by the project's `.gitignore` don't show up.
  - `TestUntouchedProjectGit`: the project's own `.git` HEAD and index are byte-for-byte unchanged after `Start` and `Stats`.
- [ ] **Step 2: Run `go test ./internal/snapshot/` and confirm it fails.**
- [ ] **Step 3: Implement it** with `exec.Command("git", "--git-dir", gd, "--work-tree", wt, ...)`.
  - Set the `GIT_INDEX_FILE` environment variable to a file inside the shadow dir.
  - Track untracked files with `git add -A` into the shadow index before each `Stats`.
  - If `git` isn't on PATH, `Start` returns an error. The UI then shows `modified files unavailable: git not found` and keeps working.
- [ ] **Step 4: Run `go test ./internal/snapshot/` and confirm it passes.**
- [ ] **Step 5: Commit** with `feat(snapshot): shadow-git tracker for modified files`.

### Task 6: Session store

**Files:**
- Create: `internal/session/session.go`
- Test: `internal/session/session_test.go`

**Interfaces:**
- Consumes: `provider.Message` (Task 2).
- Produces:
  - `type Meta struct { ID, Title, Dir, Model string; Created, Updated time.Time }`
  - `type Store struct{ Root string }`
  - `func (s Store) New(dir, model string) (*Session, error)`. The ID is `time.Now().Format("20060102-150405")` plus 4 random hex characters.
  - `type Session struct{ Meta Meta; Messages []provider.Message; ... }`
  - `func (x *Session) Append(m provider.Message) error`. It appends one JSON line to `<Root>/<id>.jsonl` and calls `fsync`.
  - `func (x *Session) SetTitle(t string) error`. The title is the first user message, truncated to 60 characters.
  - `func (s Store) List(dir string) ([]Meta, error)`. Newest first, filtered to sessions whose `Dir` matches.
  - `func (s Store) Open(id string) (*Session, error)`

Steps:

- [ ] **Step 1: Write the failing tests.**
  - `TestRoundTrip`: append 3 messages including a tool call, reopen, and the messages are deep-equal.
  - `TestListFiltersDir`.
  - `TestTornLastLine`: a truncated final line is skipped on `Open`, with no error, and the earlier messages load.
- [ ] **Step 2: Run `go test ./internal/session/` and confirm it fails.**
- [ ] **Step 3: Implement it.** The first line of each file holds `Meta` as `{"meta":{...}}`. Title updates rewrite that first line by writing a temp file and renaming it.
- [ ] **Step 4: Run `go test ./internal/session/` and confirm it passes.**
- [ ] **Step 5: Commit** with `feat(session): JSONL session store`.

### Task 7: Agent loop

**Files:**
- Create: `internal/agent/agent.go`, `prompts/system.txt`
- Test: `internal/agent/agent_test.go`

**Interfaces:**
- Consumes: `provider.Provider`, `tool.Registry`, `permission.Rules`, `session.Session`, `tokens.Measure` and `prompts.System`.
- Produces:
  - `type Event interface{}` with these concrete types:
    - `TextEvent{Text string}`
    - `ToolStartEvent{ID, Name, Args string}`
    - `ToolEndEvent{ID string; Result tool.Result; Err error}`
    - `PermissionEvent{ID, Action, Resource string; Reply chan<- bool}`
    - `UsageEvent{Breakdown tokens.Breakdown}`
    - `TurnDoneEvent{Err error; Interrupted bool}`
  - `type Agent struct { Provider provider.Provider; Model string; Tools *tool.Registry; Rules permission.Rules; Session *session.Session; Dir string }`
  - `func (a *Agent) Run(ctx context.Context, userText string, out chan<- Event)`. It runs until the model replies without tool calls, `ctx` is cancelled, or an error occurs. It always ends by sending `TurnDoneEvent`.
  - `func SystemPrompt(dir string) string`. This is `prompts.System()` with `${DIR}`, `${DATE}` and `${PLATFORM}` substituted.

Steps:

- [ ] **Step 1: Write `prompts/system.txt`.**
  - Port the text from `opencode-ref/packages/core/src/session/runner/prompt/system.txt`. Replace "OpenCode" with "springcode", and remove the `<system-update>` and `<background-result>` lines, which belong to phase 2.
  - Append an environment block with `${DIR}`, `${DATE}` and `${PLATFORM}`.
  - Target size: under 1.2 KB.
- [ ] **Step 2: Write the failing tests.** Each uses `testutil.NewMock`.
  - `TestLoopTextOnly`: one reply gives `TextEvent`s, then one `UsageEvent`, then `TurnDoneEvent{Err:nil}`. The session holds the user and assistant messages.
  - `TestLoopToolRoundTrip`:
    - Reply 1 calls `read{path:"a.txt"}`, which is allowed by default.
    - Reply 2 is text.
    - The events are, in order: `ToolStartEvent`, `ToolEndEvent`, more text, then `TurnDone`.
    - The second request body contains a `role:"tool"` message with `tool_call_id`.
  - `TestLoopPermissionDenied`: the model calls `shell`. The test answers `PermissionEvent.Reply <- false`. The tool result sent to the model is `"user denied permission"`, and the loop continues.
  - `TestLoopPermissionDenyRule`: with `{"bash":"deny"}`, no `PermissionEvent` is sent, and the tool result is `"denied by config"`.
  - `TestLoopCancelKeepsPartial`: the context is cancelled after the first delta. `TurnDoneEvent{Interrupted:true}` arrives. The session's last assistant message ends in `[interrupted]`.
  - `TestUsageMatchesServer`: the `UsageEvent` `Breakdown.Total` equals the mock's `prompt_tokens`, and `System`, `Tools` and `Chat` add up to it.
  - `TestNoHiddenTokens`: the JSON request body bytes, divided by 4, are within 10% of the estimated `Breakdown.Total` (computed with `serverPrompt=0`). This guards the "nothing hidden" rule.
- [ ] **Step 3: Run `go test ./internal/agent/` and confirm it fails.**
- [ ] **Step 4: Implement it.**
  - Tool calls in one reply run one after another, in order. Parallel execution comes in phase 2.
  - Tool output is passed through `tool.Cap`.
  - Each message is appended to the session as soon as it is complete.
- [ ] **Step 5: Run `go test ./internal/agent/` and confirm it passes.**
- [ ] **Step 6: Commit** with `feat(agent): tool-calling loop with events and cancellation`.

### Task 8: UI shell (theme, chat, input, inline diffs)

**Files:**
- Create: `internal/ui/theme.go`, `internal/ui/app.go`, `internal/ui/chat.go`, `internal/ui/input.go`
- Test: `internal/ui/chat_test.go`, `internal/ui/app_test.go`

**Interfaces:**
- Consumes: the agent events (Task 7).
- Produces:
  - `type Deps struct { Agent *agent.Agent; Config *config.Config; Spring config.Spring; Tracker *snapshot.Tracker; Store session.Store; Window int }`
  - `func New(d Deps) tea.Model`
  - `type agentMsg struct{ ev agent.Event }`. Events are bridged into Bubble Tea with a `tea.Cmd` that reads one event from the channel at a time.
  - `type chat struct{...}`, with `func (c *chat) Apply(ev agent.Event)` and `func (c *chat) View(width int) string`.

Chat rendering rules (for the implementer, not optional):
- User messages have a teal left bar. Assistant messages have a violet left bar, and their markdown is rendered with glamour at the chat width.
- A tool row looks like `  <name in yellow>  <Result.Title>`, with a dim spinner while it runs and a red `✗ <err>` if it fails.
- For `write` and `edit`, the unified `Diff` is rendered below the row. `+` lines are teal, `-` lines red, and `@@` lines dim. Diffs over 40 lines are folded, showing the first 20 plus `… N more lines (enter to expand)`.

Steps:

- [ ] **Step 1: Write the failing tests.**
  - `TestChatToolRow`: applying `ToolStart` then `ToolEnd{Title:"a.go +1 -1", Diff: ...}` gives a `View(80)` that contains `a.go +1 -1` and the diff lines. Strip ANSI codes before asserting.
  - `TestChatDiffFold`: a 100-line diff shows `… 80 more lines`.
  - `TestChatInterrupted`: `TurnDone{Interrupted:true}` shows `[interrupted]`.
  - `TestAppSubmitStartsTurn`: typing `hi` and pressing enter calls the agent. Use a fake `Run` that sends text and done. Afterwards the chat contains `hi` and the reply, and the input is empty.
  - `TestCtrlCCancelsTurnThenQuits`: the first ctrl+c during a turn cancels it. A ctrl+c while idle quits.
- [ ] **Step 2: Run `go test ./internal/ui/` and confirm it fails.**
- [ ] **Step 3: Implement it.**
  - The chat is a `viewport` that follows the bottom of the conversation unless you have scrolled up.
  - The input is a `textarea`. Enter sends, and shift+enter or alt+enter adds a newline.
  - Keys: ctrl+c cancels or quits, pgup/pgdn scroll, and ctrl+o opens the model picker (Task 10).
- [ ] **Step 4: Run `go test ./internal/ui/` and confirm it passes.**
- [ ] **Step 5: Commit** with `feat(ui): chat, input, inline diffs`.

### Task 9: Sidebar and status bar (layout A + bottom bar)

**Files:**
- Create: `internal/ui/sidebar.go`, `internal/ui/sections/model.go`, `internal/ui/sections/context.go`, `internal/ui/sections/files.go`, `internal/ui/statusbar.go`
- Modify: `internal/ui/app.go` (layout)
- Test: `internal/ui/sidebar_test.go`, `internal/ui/sections/sections_test.go`

**Interfaces:**
- Produces the extension point from spec goal 7:
  - `type State struct { ProviderName, ModelName string; Window int; Breakdown tokens.Breakdown; Files []snapshot.FileStat; FilesErr error; Mode string; Busy bool }`
  - `type Section interface { ID() string; Title() string; View(s State, width int) string }`
  - `func RegisterSection(s Section)` and `func Sections(order []string) []Section`
  - `type Item interface { ID() string; View(s State) string }`, with `func RegisterItem(i Item)`
  - The `sections` package registers `model`, `context` and `files` in `init()`. The status bar items are `mode`, `model`, `ctx`, `files`, `agents` (phase 2, shows `agents 0`) and `mcp` (phase 3, shows `mcp 0/0`).
  - Adding a section means adding one file with a type and a line calling `RegisterSection(...)`. Document this in the README.

Rendering (from the spec mockup):
- `model` section: the model name, then a dim line with the provider name.
- `context` section:
  - A first line `18.4k / 32k` with `57%` right-aligned in pink.
  - A bar that is `width` cells wide, filled with a violet-to-pink gradient.
  - A dim line `system 1.1k · tools 2.3k · chat 15.0k`.
  - If the window is unknown, show `18.4k / ?` and leave the bar empty.
  - Numbers are formatted with `tokens.Fmt` (Task 3).
- `files` section:
  - One row per file, with the path left-aligned and `+A` teal and `-R` red right-aligned.
  - A path longer than the space is truncated from the left with `…`.
  - With no files, show dim `no changes yet`. If the tracker failed, show `FilesErr` in dim.
- Status bar: `BUILD │ qwen3.8-27b │ ctx 57% │ 3 files +67 -4 │ agents 0 │ mcp 0/0`. Mode is shown as a violet pill, and the rest in dim. It is hidden when `Spring.StatusbarHidden` is true.
- Sidebar width is a fixed 32 columns, with a `deep` left border. It is hidden when the terminal is narrower than `Spring.SidebarMinWidth`.
- The tracker's `Stats()` is refreshed after every `ToolEndEvent` and every `TurnDoneEvent`.

Steps:

- [ ] **Step 1: Write the failing tests.** Strip ANSI codes before asserting.
  - `TestContextSection`: `Window 32768`, `Total 18400` and a breakdown of `1100/2300/15000` give lines containing `18.4k / 32.8k`, `56%` and `system 1.1k · tools 2.3k · chat 15.0k`.
  - `TestContextUnknown`: `Window 0` gives a line containing `18.4k / ?` and no `%`.
  - `TestFilesSection`: two stats give two rows in path order, with `+24 -3`. A long path is truncated with a leading `…` to fit the width.
  - `TestFilesEmpty`: shows `no changes yet`.
  - `TestSectionOrder`: `Sections([]string{"files","model"})` returns them in that order and skips unknown IDs.
  - `TestStatusbarHidden`: with `StatusbarHidden` set, the app view's last line is the input box.
  - `TestSidebarAutoHide`: sending `tea.WindowSizeMsg{Width:140}` shows the sidebar. Then `{Width:90}` hides it, and the chat width becomes 90.
- [ ] **Step 2: Run `go test ./internal/ui/...` and confirm it fails.**
- [ ] **Step 3: Implement it**, joining chat and sidebar with `lipgloss.JoinHorizontal`.
- [ ] **Step 4: Run `go test ./internal/ui/...` and confirm it passes.**
- [ ] **Step 5: Commit** with `feat(ui): sidebar sections and status bar`.

### Task 10: Dialogs (permission, model picker, sessions)

**Files:**
- Create: `internal/ui/dialogs.go`
- Modify: `internal/ui/app.go`
- Test: `internal/ui/dialogs_test.go`

**Interfaces:**
- Consumes: `agent.PermissionEvent` (Task 7), `config.Config` (Task 1) and `session.Store` (Task 6).
- Produces the following behaviour, all inside `app.go`:
  - **Permission dialog:** when a `PermissionEvent` arrives, a centred box shows `Allow shell: go test ./...?` with the choices `[y] yes  [a] always this session  [n] no`. `a` adds an in-memory allow rule for that action for the rest of the session.
  - **Model picker (ctrl+o):** a filterable list of `provider/model` entries, grouped by provider. Unsupported providers are dimmed, show `not supported yet`, and can't be selected. Choosing one sets `Agent.Model` and the provider, and the sidebar updates. The window size is looked up again with `tokens.Window`.
  - **Session list (ctrl+s):** sessions for this directory, newest first, showing title and time. Enter resumes one: messages are loaded into the agent, and the chat is rebuilt from them.

Steps:

- [ ] **Step 1: Write the failing tests.**
  - `TestPermissionYes`: a `PermissionEvent` arrives, the user presses `y`, and `true` comes back on `Reply`.
  - `TestPermissionAlways`: the user presses `a`. A second `shell` call in the same session is auto-allowed, with no dialog.
  - `TestPickerUnsupportedDisabled`: enter on `claude/...` does nothing.
  - `TestPickerSwitch`: selecting `lmonster/muse-glimmer` sets `Agent.Model == "meta/muse-glimmer"`, and the status bar shows `muse-glimmer`.
  - `TestResumeSession`: a stored session with 2 messages shows both in the chat after enter.
- [ ] **Step 2: Run `go test ./internal/ui/` and confirm it fails.**
- [ ] **Step 3: Implement it** with a bubbles `list` for the picker and the session list.
- [ ] **Step 4: Run `go test ./internal/ui/` and confirm it passes.**
- [ ] **Step 5: Commit** with `feat(ui): permission dialog, model picker, session list`.

### Task 11: `spring` binary, end-to-end test, README

**Files:**
- Create: `cmd/spring/main.go`, `cmd/spring/main_test.go`, `README.md`
- Test: `cmd/spring/main_test.go`

**Interfaces:**
- Consumes everything above.
- Flags:
  - `spring [-m provider/model] [-c|--continue] [-s|--session ID] [--print "prompt"]`.
  - `--print` runs one turn without the TUI. It prints the assistant text to stdout and tool rows to stderr, and auto-denies anything that would ask for permission. This makes end-to-end testing and phase 5 benchmarks possible.
  - `-c` resumes the newest session for the current directory.
- Exit codes:
  - 0: success.
  - 1: runtime or provider error, as a one-line message.
  - 2: config error, as a `SyntaxError` line.

Steps:

- [ ] **Step 1: Write the failing test.**
  - `TestPrintEndToEnd` builds the binary with `go build`.
  - It points `OPENCODE_CONFIG` at a temp config whose provider `baseURL` is a `testutil` mock, scripted with a `read` call and then the text `done`.
  - It runs `spring --print "read a.txt"` in a temp dir that contains `a.txt`.
  - Assert exit code 0, stdout `done`, stderr containing `read`, and the mock's second request containing the contents of `a.txt`.
  - `TestBadConfigExit2`: a malformed config gives exit code 2 and stderr matching `^.*opencode.jsonc:\d+: `.
- [ ] **Step 2: Run `go test ./cmd/spring/` and confirm it fails.**
- [ ] **Step 3: Implement `main.go`.**
  - Load the config and the springcode settings.
  - Resolve the model: the `-m` flag, otherwise `cfg.Model`, otherwise the first supported model. With none, exit 2 with `no model configured`.
  - Build the provider, registry, rules, tracker, store and agent, then run the TUI with `tea.WithAltScreen()`, or `--print` mode.
- [ ] **Step 4: Run `go test ./...` and confirm everything passes.**
- [ ] **Step 5: Write `README.md`.**
  - Cover install (`go build -o spring ./cmd/spring && ln -sf "$PWD/spring" ~/.local/bin/spring`), keys, the config files it reads, `springcode.jsonc` options, and "Adding a sidebar section" (the one-file recipe from Task 9).
  - Add a screenshot placeholder. The screenshot is taken against the mock server, as in `lmodels`.
- [ ] **Step 6: Manual check against lmonster.**
  - Run `spring` in `~/Documents/visual_code/lmodels` and ask `list the go files and read api.go`.
  - Confirm that streaming, tool rows, the context meter and the bottom bar work, and that a `shell` call asks for permission.
  - Record the first-request token count shown in the breakdown in the README under "Baseline".
- [ ] **Step 7: Commit** with `feat: spring binary, end-to-end test, README`.
