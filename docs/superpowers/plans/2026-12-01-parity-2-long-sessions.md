# Parity project 2: long sessions — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** a long task keeps working (instructions, compaction, retries), a bad turn can be taken back (undo/redo), and every token used is visible per model.

**Architecture:** a wrapper around every `provider.Provider` writes a usage log. The session file gains step numbers on messages and marker lines; `Session.Messages` becomes the view computed from them. Compaction, undo and redo only append markers. The shadow git repo takes a tree before and after each model step that can change files.

**Tech Stack:** Go 1.27, Bubble Tea, git CLI (already required by snapshots).

**Spec:** `docs/superpowers/specs/2026-11-30-opencode-parity-1-3-design.md` § Project 2 and "What the project is". Reference (read-only): `../opencode-ref/packages/core/src/{session/compaction.ts,session/revert.ts,model-retry.ts,config/plugin/instruction.ts}`, `packages/ai/src/provider-error.ts`, `packages/util/src/activity-calendar.ts`, `packages/tui/src/feature-plugins/system/stats.tsx`.

**Branch:** `feat/opencode-parity` (on top of project 1, 54fbc1d).

## Global Constraints

- No new dependencies. The built-in tool definitions sent to the model don't change.
- Nothing is sent to a model that the breakdown or usage statistics don't show.
- Existing session files open unchanged; an older springcode skips the new lines.
- `/undo` never loses work that `/redo` can't bring back. Nothing outside the project root is ever written or deleted.
- No network or git work on the path to the first frame. `Update` never blocks.
- Project 1's rules stay: a deny is never bypassed, PLAN's limits stay, springcode never writes opencode's files, no `{file:}`/`{env:}` value in notes or errors.
- A model that isn't loaded on LM Studio is never loaded for a summary, and nothing is asked: the current model is used.
- Prompt text adapted from opencode goes in `prompts/` with credit in `CREDITS.md`.
- Tests use temp dirs, mock servers and an injected clock; no real sleeps over 100 ms. HOME, XDG_DATA_HOME, OPENCODE_CONFIG and SPRINGCODE_CONFIG are temp paths.
- Tests are written first and seen failing. Every task ends with `go vet ./... && go test ./...` passing. Commits end with the session's attribution line.

## Review Focus

1. The user quits or presses esc mid-stream → the usage of that request is still recorded (Task 1).
2. The connection drops after half an answer → retry replaces the half; it is not shown or stored twice (Task 4).
3. Compaction lands between a tool call and its result, or the conversation is one giant tool output → the next request is still valid and smaller (Task 6).
4. The user edits a file by hand after the agent did, then `/undo` → restored, and `/redo` brings the user's version back (Task 9).
5. springcode is killed between writing a marker and restoring files → the session opens, says so once, and `/redo` still works (Task 9).

## File map

| File | Responsibility |
|---|---|
| `internal/usage/log.go`, `wrap.go`, `stats.go` | append-only log, provider wrapper, totals |
| `internal/ui/stats.go` | statistics screen |
| `internal/instructions/` | finding and reading instruction files |
| `internal/provider/errors.go`, `retry.go` | error classes, backoff |
| `internal/session/session.go`, `view.go` | step numbers, markers, computed view |
| `internal/compact/` | when, what to keep, the summary request |
| `internal/snapshot/` | trees, changed files, restore |
| `internal/ui/undo.go` | `/undo`, `/redo`, `/compact` |

---

### Task 1: Usage log

**Files:** Create `internal/usage/log.go`, `wrap.go`, tests. Modify `internal/provider/{provider,openai}.go`, `internal/agent/{agent,runner}.go`, `internal/ui/dialogs.go`, `cmd/spring/main.go`.

**Produces:**
```go
type Entry struct {
    Time time.Time; Model string /* provider/key */; Project, Session, Kind string // main|sub|print|compact
    Input, Cached, Output, Reasoning int; Estimated bool
}
func Open(dataDir string) *Log                 // <dataDir>/usage.jsonl, mode 0600, created on first write
func (l *Log) Append(Entry) error              // one O_APPEND write per line
func (l *Log) Read(from time.Time) ([]Entry, error) // bad lines skipped
func (l *Log) Flush(d time.Duration) bool      // waits for running recorders, at most d
func (l *Log) Wrap(p provider.Provider, model string, meta func() Meta) provider.Provider
type Meta struct{ Project, Session, Kind string }
provider.Event: CachedTokens, ReasoningTokens int
```
- Recorded once per request the server accepted (HTTP 200), whatever happens after: answered, broken off, cancelled. A refused request isn't recorded.
- Server counts are used when sent: `prompt_tokens`, `completion_tokens`, `prompt_tokens_details.cached_tokens`, `completion_tokens_details.reasoning_tokens`. Otherwise `Input` is `tokens.Measure`'s total for the request, `Output` streamed bytes / 4, and `Estimated` is true.
- Every provider the app makes is wrapped: startup, `switchModel`, `resolver` (sub-agents).
- A failing log never fails a request: one note per run. Quitting flushes for at most 500 ms.
- No prompt text, tool arguments, API key or base URL is stored.

- [ ] **Step 1: Write failing tests** — `TestAppendConcurrent` (two processes × 200 lines, all parse), `TestRecordsServerCounts`, `TestEstimatesWithoutUsage`, `TestRecordsCancelled`, `TestRecordsBrokenStream`, `TestRefusedNotRecorded` (401, 500), `TestLogFailureIsANote`, `TestNoSecrets` (file holds neither prompt nor key), `TestKinds` (main, sub, print), cmd: `TestPrintRecordsUsage`, `TestQuitFlushes`
- [ ] **Step 2:** run them → FAIL
- [ ] **Step 3: Implement.** The wrapper forwards events on its own channel and writes the entry when the inner channel closes.
- [ ] **Step 4:** `go vet ./... && go test ./... && go test -race ./internal/usage ./internal/agent` → ok
- [ ] **Step 5:** commit `feat(usage): record every request's tokens per model`

### Task 2: Usage statistics screen

**Files:** Create `internal/usage/stats.go`, `internal/ui/stats.go`, tests. Modify `internal/ui/{app,commands}.go`, `internal/config/config.go` (`Model.Cost`).

**Produces:**
```go
type Period int // Today, Week, Month, Year, All
func Summarize(es []Entry, p Period, now time.Time) Stats
type Stats struct {
    Total, Sessions, ActiveDays, Streak int; Days map[string]int // requests per local day
    Models []ModelStats; From, To time.Time
}
type ModelStats struct{ Model string; Requests, Input, Cached, Output, Reasoning, Total int; Estimated bool }
config.Model.Cost *Cost // {Input, Output, CacheRead float64} per million; nil unknown
```
- `Total` = input + output (cached is part of input, reasoning of output). Models sorted by total, then name. Week = last 7 days, Month = last 30, Year = since 1 January, local time. Streak = longest run of active days in the period. Sessions counts main sessions.
- `cost`: an object, or the first entry without a `tier` in a list.
- Command `stats`, alias `usage`, description `usage statistics`; in the ctrl+p menu. Full screen, opens at This year; left/right changes period, up/down scrolls, esc or q closes. The log is read in a command, not in `Update`; meanwhile `reading usage…`.
- Layout as the spec's sketch: title and period, large total, calendar (Monday first, 4 shades, as many weeks as fit, hidden when under 12 rows or 44 columns), streak/active days/sessions, model table with bars. Narrow terminals drop bar, then cached, then requests. Estimated totals get `~`. Cost column only when a listed model has `cost`, `–` for others. Empty: `no usage recorded yet (counting started with this version)`.

- [ ] **Step 1: Write failing tests** — `TestSummarizePeriods` (boundaries at local midnight, DST change), `TestTotalsCountOnce`, `TestStreak`, `TestSessionsCountMainOnly`, `TestCostForms`; ui: `TestStatsScreen` golden at 120×40, 80×24 and 50×20, `TestStatsPeriods`, `TestStatsEmpty`, `TestStatsEstimatedMark`, `TestStatsInMenu`, `TestStatsDoesNotBlock`
- [ ] **Step 2:** run → FAIL
- [ ] **Step 3: Implement**
- [ ] **Step 4:** `go vet ./... && go test ./...` → ok
- [ ] **Step 5:** commit `feat(ui): usage statistics`

### Task 3: Instructions

**Files:** Create `internal/instructions/instructions.go`, tests. Modify `internal/config/{config,check}.go`, `internal/tokens/tokens.go`, `internal/agent/{agent,runner}.go`, `internal/ui/{dialogs,app}.go`, `internal/ui/sections/context.go`, `cmd/spring/main.go`.

**Produces:**
```go
type File struct{ Path, Content string }
type Loader struct{ Global []string; Project project.Project; Sources []Source } // Source{Pattern, Dir string}
func (l *Loader) Start(ctx context.Context)             // fetches URLs in the background, 5 s each
func (l *Loader) Load(ctx context.Context) ([]File, []string) // files read now; waits for URLs
func Render([]File) string                              // "Instructions from: <path>\n<content>" joined by a blank line
Config.Instructions []instructions.Source
Agent.Instructions func(ctx context.Context) []instructions.File
tokens.Breakdown.Instructions int; tokens.Measure gains parameter instructions string before tools
```
- Global: the first existing of `~/.config/springcode/AGENTS.md`, `~/.config/opencode/AGENTS.md` (the folders of the global config files), `~/.claude/CLAUDE.md`; `configSource` filters the first two. Project: working directory up to the root, nearest first; `AGENTS.md`, or `CLAUDE.md` where a folder has none. Configured `instructions` add up over files; a relative pattern is searched upwards from the working directory to the root; `~/`, absolute paths, `**` globs and http(s) URLs work; matches sorted; each real file once.
- Regular files up to 1 MB; others, and failed URLs, are notes. Read at the start of each turn; URLs once at startup.
- System text order: system prompt, agent prompt, instructions, plan line. Sub-agents get them. Breakdown row `instructions` between system and tools, hidden when 0; `System` excludes them.

- [ ] **Step 1: Write failing tests** — `TestGlobalFirstWins`, `TestClaudeFallback` (per folder), `TestWalkStopsAtRoot`, `TestNearestFirst`, `TestPatterns`, `TestURL` (ok, slow, 404), `TestEachFileOnce` (symlink), `TestFIFO`; agent: `TestInstructionsInSystem` (order), `TestReReadEachTurn`, `TestSubagentGetsInstructions`; tokens: `TestMeasureInstructions` (parts sum to the server total); section row; cmd: `TestPrintInstructions`, `TestConfigSourceInstructions`
- [ ] **Step 2:** run → FAIL
- [ ] **Step 3: Implement**
- [ ] **Step 4:** `go vet ./... && go test ./...` → ok
- [ ] **Step 5:** commit `feat: AGENTS.md and CLAUDE.md instructions`

### Task 4: Provider errors and retries

**Files:** Create `internal/provider/retry.go`, tests. Modify `internal/provider/{errors,openai}.go`, `internal/agent/{agent,runner}.go`, `internal/ui/{chat,app,agents}.go`, `cmd/spring/main.go`.

**Produces:**
```go
type Error struct{ Status int; Msg string; RetryAfter time.Duration; Class Class; Err error }
type Class int // Fatal, Retryable, Unreachable, Timeout, Overflow
func Classify(err error) Class
type Backoff struct{ /* attempt counts, first unreachable time */ }
func (b *Backoff) Next(err error, now time.Time, jitter func() float64) (time.Duration, bool)
agent.RetryEvent{ Attempt, Max int; Delay time.Duration; Reason string } // consumer drops this request's partial output
Agent.KeepPartial bool      // --print: no retry once text was sent
Agent.Sleep func(context.Context, time.Duration) error // nil: timer
```
- Retryable: connection refused/reset, unexpected end of stream, bad chunk, 408, 425, 429, 5xx incl. 530. Fatal: other 4xx, and quota/billing (402, or opencode's `QUOTA_CODES`/`QUOTA_TEXT`). Overflow: opencode's context-overflow patterns on 400/413 bodies and in-stream errors. Unreachable: DNS failure, no route, network down.
- Delays 2, 4, 8, then 10 s, ×0.8–1.2, at most 10; `Retry-After` (seconds or date) is a minimum, capped at 15 min; Unreachable: 2 s doubling to 30 s for one hour, separate count; Timeout at most 3.
- Only before any tool of that response ran (tools run after the stream ends, so always). Cancelling during a wait ends the turn as interrupted. Out of attempts: today's behaviour.
- Row: `retrying in 4s (2/10): <reason>`, replaced by the next try; sub-agents show it on their row. Reasons are one line, control characters cleaned, never the key.

- [ ] **Step 1: Write failing tests** — `TestClassify` table, `TestBackoffSequence`, `TestRetryAfter` (seconds, date, cap), `TestUnreachableHour`, `TestTimeoutThree`; agent: `TestRetriesThenSucceeds`, `TestPartialReplaced` (session holds the answer once), `TestNoRetryFatal`, `TestQuotaFatal`, `TestCancelDuringWait`, `TestSubagentRetries`, `TestPrintNoRetryAfterText`; ui: `TestRetryRow`
- [ ] **Step 2:** run → FAIL
- [ ] **Step 3: Implement**
- [ ] **Step 4:** `go vet ./... && go test ./... && go test -race ./internal/agent` → ok
- [ ] **Step 5:** commit `feat(agent): retry failed requests`

### Task 5: Session steps and markers

**Files:** Create `internal/session/view.go`, tests. Modify `internal/session/session.go`, `internal/agent/{agent,runner}.go`, `internal/ui/{app,agents,dialogs}.go`.

**Produces:**
```go
type Step struct{ N int; Text, Agent string; Started time.Time } // Agent: "@name" launches
func (x *Session) BeginStep(text, agent string) (int, error)
func (x *Session) AppendStep(m provider.Message, step int) error // Append uses the current step
func (x *Session) Compact(c Compaction) error
type Compaction struct{ Summary string; Keep int /* message number */; Before, After, Request int; Auto bool; Step int }
func (x *Session) Undo(u Undone) error            // u: From step, Saved tree, Files
func (x *Session) FinishUndo() error              // files restored; also ends a redo
func (x *Session) UndoPending() bool              // an undo or redo without its finish line
func (x *Session) Redo() (Undone, bool, error)
func (x *Session) Commit() error                  // makes pending undos final
func (x *Session) AddSnap(s Snap) error           // Snap{Step int; Before, After string}
func (x *Session) Steps() []Step                  // not undone
func (x *Session) History() []Item                // everything shown: messages and compactions, not undone
x.Messages                                        // the model's view, recomputed after each marker
```
- File lines: existing `meta`/`msg`, plus `step`, `compact`, `undo`, `redo`, `finish`, `commit`, `snap`; `msg` gains `n` (message number) and `step`. Every append is one write and fsync, as today.
- Undoing step S hides messages, compactions and steps numbered S or higher, **by step number, not position**: a report of an earlier step's sub-agent stays.
- Model view: newest visible compaction → one user message `<conversation-checkpoint>\n<summary>\n…\n</summary>\n</conversation-checkpoint>`, then visible messages numbered `Keep` or higher. Without one: all visible messages.
- Old files: each user message that is neither a `<background-result` nor the agent-report request starts a step; no snaps.
- Steps: a typed message that starts a turn begins one; steering, reports and auto-turns join the launching step; `@name` begins its own and its report carries that number.

- [ ] **Step 1: Write failing tests** — `TestOldFileSteps`, `TestUndoHidesByStep` (report of an earlier step arriving later stays), `TestUndoTwiceRedoTwice`, `TestCommitDropsRedo`, `TestCompactionView`, `TestUndoBeforeCompaction` (marker hidden, full messages back), `TestUndoAfterCompaction`, `TestMarkersSurviveReopen`, `TestTornMarker`, `TestOlderReaderSkips` (decode with main's record struct), `TestToolPairsStayTogether`; agent/ui: step numbers for typed, auto-turn, steering stand-in, `@agent`
- [ ] **Step 2:** run → FAIL
- [ ] **Step 3: Implement**
- [ ] **Step 4:** `go vet ./... && go test ./...` → ok
- [ ] **Step 5:** commit `feat(session): steps and markers`

### Task 6: Compaction engine

**Files:** Create `internal/compact/compact.go`, `select.go`, tests, `prompts/compact.txt`, `prompts/compact_update.txt`, `prompts/compact_nudge.txt`. Modify `prompts/embed.go`, `prompts/CREDITS.md`, `internal/config/{config,check}.go`.

**Produces:**
```go
type Settings struct{ Auto bool; Buffer string /* "" | "20%" | "16000" */; Keep int }
func Ceiling(window int, s Settings) int // 0: unknown, never due
func Due(used, window int, s Settings) bool
func Split(msgs []provider.Message, keepTokens int) (cut int, ok bool) // never between a call and its result
type Request struct{ Provider provider.Provider; Model, System string; Tools []provider.ToolDef
    Messages []provider.Message; Previous string; Budget int }
func Summarize(ctx context.Context, r Request) (summary string, requestTokens int, err error)
Config.Compaction compact.Settings
```
- Config: `compaction.auto` (true), `buffer` (percent or tokens), `keep.tokens` (15000); older `reserved` → buffer, `preserve_recent_tokens` → keep; `background`, `prune`, `tail_turns` ignored without a note. Bad values: note and default.
- Ceiling = window − buffer; unset buffer = max(15%, 16000); any buffer is capped at 40% of the window. Kept = min(keep, window/4).
- Split moves the cut back to a message that is not a tool result; a single last exchange larger than the limit is cut before its newest call/result group; nothing to compact → `ok` false.
- The request repeats the same system, tools and messages, then the prompt as a user message (prefix cache). If it exceeds Budget, levels apply to the oldest exchanges first: tool outputs cut to 2000 characters (head and tail), outputs removed and inputs cut, user text only, omitted. A reply that is empty, is a tool call, or lacks `## Objective` gets one nudge, then an error. Temperature unset.
- Prompt text: opencode's `SUMMARY_TEMPLATE`, `SUMMARY_RULES`, `buildPrompt` (first and update forms), `NUDGE`.

- [ ] **Step 1: Write failing tests** — `TestCeiling` (8k, 32k, 128k windows; percent, tokens, too large, unknown), `TestDue`, `TestSplit` (pairs, several calls in one message, giant output, one message, all small), `TestSummarizePrefix` (identical leading messages), `TestUpdatePrompt`, `TestLevels` (fits budget, order of loss, still valid pairs), `TestNudge`, `TestNudgeFails`, `TestConfigForms`
- [ ] **Step 2:** run → FAIL
- [ ] **Step 3: Implement**
- [ ] **Step 4:** `go vet ./... && go test ./...` → ok
- [ ] **Step 5:** commit `feat(compact): summaries of long conversations`

### Task 7: Compaction in the loop and the UI

**Files:** Modify `internal/agent/{agent,runner}.go`, `internal/ui/{chat,app,commands,dialogs,agents}.go`, `internal/ui/sections/context.go`, `internal/tokens/tokens.go`, `cmd/spring/main.go`. Create `internal/ui/undo.go` (the `/compact` part), tests.

**Produces:**
```go
Agent.Window func() int; Agent.Compaction compact.Settings; Agent.Summarizer func() (provider.Provider, string) // nil: own
func (a *Agent) Compact(ctx context.Context, out chan<- Event) error // manual
agent.CompactEvent{ Running bool; Before, After int; Summary string; Err error; Auto bool }
tokens.Windows // concurrency-safe cache: config limit, else LM Studio lookup, per model ref
```
- Before each request: used = last server prompt + completion tokens + estimate of what was added since, else `Measure`; due → compact, then continue the turn. A failed auto compaction is a row and the turn goes on; it isn't tried again until the next message.
- Overflow error: compact with budgets 0.85, 0.7, 0.5, 0.35 of the rejected size, retrying the request after each; then fail with `the conversation doesn't fit the model's context, even after compaction`. With `auto: false` overflow fails with `context full: run /compact`.
- Summarizer: the model of an agent named `compaction` if it is supported and, on LM Studio, loaded; else the current model. Usage kind `compact`.
- `/compact` ("summarize the conversation to free context"): during a turn it runs when the turn ends; esc cancels it and changes nothing. Sub-agents compact too.
- Row: `compacting…`, then collapsible `compacted · 91k → 18k tok`, expanding to the summary. Earlier rows stay in the chat. Context section: `other requests 2.1k` (sum of `Request` in this session's visible compactions), hidden when 0.

- [ ] **Step 1: Write failing tests** — agent: `TestAutoCompactsBeforeRequest`, `TestContinuesTurnAfter`, `TestOverflowShrinks`, `TestOverflowGivesUp`, `TestAutoOff`, `TestUnknownWindowNeverAuto`, `TestFailedCompactionNotRepeated`, `TestCompactCancelled`, `TestSubagentCompacts`, `TestSummarizerNotLoaded` (no load request is sent); ui: `TestCompactRow`, `TestCompactWaitsForTurn`, `TestHistoryStaysAfterReopen`, `TestOtherRequestsRow`; cmd: `TestPrintCompacts`
- [ ] **Step 2:** run → FAIL
- [ ] **Step 3: Implement**
- [ ] **Step 4:** `go vet ./... && go test ./... && go test -race ./internal/agent ./internal/ui` → ok
- [ ] **Step 5:** commit `feat: automatic compaction and /compact`

### Task 8: Snapshots per step, and restore

**Files:** Create `internal/snapshot/restore.go`, tests. Modify `internal/snapshot/snapshot.go`, `internal/agent/{agent,runner}.go`, `internal/ui/{app,sidebar}.go`, `internal/ui/sections/files.go`, `cmd/spring/main.go`.

**Produces:**
```go
func Start(p project.Project, dataDir string) (*Tracker, error) // root; too large → p.Dir; then today's error
func (t *Tracker) Take(ctx context.Context, label string) (tree string, err error) // also keeps a ref
func (t *Tracker) Changed(before, after string) ([]string, error)                  // root-relative
func (t *Tracker) Restore(ctx context.Context, files map[string]string) error     // path → tree
func (t *Tracker) Prune(now time.Time) error                                       // refs older than 30 days
Agent.Snap func(ctx context.Context) (string, error)  // nil: none
```
- A step is snapshotted when it holds a call to a tool other than read, glob, grep, list, skill, subagent: before the first and after the last tool, the after also when cancelled or failed (detached context). Limit 5 s each; a timeout or error turns snapshots off for the session with one note. `Session.AddSnap` is written only when the trees differ. Sub-agent steps are written to the parent session with the launching step.
- Refs `refs/springcode/<unix>-<label>`; `Prune` runs in the background after start.
- `Restore`: paths present in the tree are checked out with a private index and literal pathspecs; absent ones are deleted, then empty parent folders inside the root. Refused: `..`, absolute paths, a path whose parent is now a link leaving the root, `.git`. Modes, links and binary content are kept. Ignored files are never touched.
- The sidebar's modified files stay relative to the working directory (`../b/x` outside it).

- [ ] **Step 1: Write failing tests** — `TestTakeAndChanged` (new, edited, deleted, renamed, exec bit, link, binary, names with spaces/newlines/`:`/leading `-`), `TestRestore` for each, `TestRestoreRefusesOutside` (link parent, `..`, `.git`), `TestIgnoredUntouched`, `TestUserRepoUntouched` (project `.git` byte-identical), `TestPrune`, `TestRootFallsBack`, `TestConcurrentTakeAndStats` (-race), `TestSlowSnapshotTurnsOff`; agent: `TestSnapOnlyForChangingTools`, `TestSnapAfterCancel`, `TestSubagentSnapsInParent`
- [ ] **Step 2:** run → FAIL
- [ ] **Step 3: Implement**
- [ ] **Step 4:** `go vet ./... && go test ./... && go test -race ./internal/snapshot ./internal/agent` → ok
- [ ] **Step 5:** commit `feat(snapshot): trees per step, restore`

### Task 9: Undo and redo

**Files:** Modify `internal/ui/undo.go`, `internal/ui/{app,commands,chat,agents,dialogs}.go`. Create tests.

**Consumes:** Task 5 markers, Task 8 `Take`/`Changed`/`Restore`.

- `/undo` ("take back the last message and its file changes"), `/redo` ("bring it back").
- Order: while a turn runs, cancel it and continue when it ended; while sub-agents run, `sub-agents are still working: wait or press esc first`; nothing left, `nothing to undo`. Then: save the current tree, write the undo marker (saved tree, files), restore each file to the earliest `Before` among the undone step's snaps, write `finish`, rebuild the chat, put the step's text in the input (kept text already there stays, after a blank line).
- The row: `undone: 3 files restored` with the names when expanded, plus when it applies `messages only: no snapshots for this step`, and `not restored: <name> (<reason>)`. Help and README state the limits: ignored files, outside the project, shell effects elsewhere, nested git repositories.
- Repeated `/undo` goes back further; each redo restores the state saved by the matching undo. A new typed message or `@agent` writes `commit`; `!`-style notes, `/model`, `/config` don't.
- A restore error leaves the marker, reports what failed, and `/redo` returns to the saved tree. On opening a session with `UndoPending`, show `the last undo may be incomplete: /redo brings the files back`.
- All git work runs in a command; input is kept, sending waits (`busy: restoring files`).
- Sub-agent sessions and their rows of undone steps are hidden, and shown again by redo.

- [ ] **Step 1: Write failing tests** — `TestUndoRestoresFilesAndText`, `TestUndoTwiceRedoTwice` (files byte-identical at each stage), `TestUndoAgentCreatedAndDeleted`, `TestUndoLeavesOtherFiles`, `TestUndoThenUserEditRedo` (focus 4), `TestUndoAfterManualEdit`, `TestUndoDuringTurn`, `TestUndoRefusedWithSubagents`, `TestUndoFinishedSubagentEdits` (landed after the turn), `TestUndoAgentLaunch`, `TestUndoAcrossCompaction`, `TestNewMessageCommits`, `TestUndoOldSession`, `TestUndoNoTracker`, `TestKilledBetween` (focus 5), `TestRestoreErrorReported`, `TestUndoKeepsDraft`
- [ ] **Step 2:** run → FAIL
- [ ] **Step 3: Implement**
- [ ] **Step 4:** `go vet ./... && go test ./... && go test -race ./internal/ui` → ok
- [ ] **Step 5:** commit `feat: /undo and /redo`

### Task 10: Documentation and end-to-end check

**Files:** Modify `README.md`, `internal/ui/commands.go` (help), `docs/superpowers/STATUS.md`. Create `cmd/spring/long_test.go`.

- [ ] **Step 1: Write `TestLongSession`**: the binary against a mock server with a 16k window: an AGENTS.md reaches the request; a dropped stream is retried; the conversation compacts and goes on; the usage log holds every accepted request with the right kinds and totals; a reopened session (`-c`) sends the checkpoint. Each part fails under one mutation (`go test -overlay` through `GOFLAGS`).
- [ ] **Step 2:** `go test ./cmd/spring -run TestLongSession` → PASS; a failure is a bug in Tasks 1–9, fixed there.
- [ ] **Step 3: README**: commands `/stats`, `/compact`, `/undo`, `/redo`; short sections "Instructions", "Long sessions", "Undo" with its limits; every sentence checked against the binary or a test. Upgrade list: instruction files are now sent; nothing else.
- [ ] **Step 4: Measure** against 54fbc1d with the mock server, 20 runs: `--version`, `--print` to first request (no instruction files: request byte-identical), a step with snapshots in a 5,000-file repo. Write into `STATUS.md`.
- [ ] **Step 5:** `go vet ./... && go test ./... -count=1` → ok
- [ ] **Step 6:** commit `docs: long sessions; parity project 2 done`
