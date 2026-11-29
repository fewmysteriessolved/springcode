# Agents and skills implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans. Steps use `- [ ]`.

**Goal:** primary agents and sub-agents (`@name`, a background `subagent` tool, model per agent), and on-demand skills. Both are compatible with opencode's files.

**Architecture:**
- `internal/agents` loads agent definitions.
- `internal/skills` discovers skills and provides the `skill` tool.
- `internal/agent` gains a `Runner`. It owns the background sub-agents: a scheduler with a parallel limit, child `Agent`s with their own registry, rules and model, and result delivery.
- The UI shows sub-agents as rows wrapping a nested `chat`, and routes their permission prompts.
- `internal/lmstudio` checks and loads models.

**Spec:** `docs/superpowers/specs/2026-11-29-springcode-design.md` § "Addendum: agents and skills". Opencode reference: `../opencode-ref/packages/core/src/tool/plugin/subagent.ts` and `skill.ts` (MIT; port the tool description text into `prompts/tools/`).

**Branch / worktree:** `feat/agents-skills` in `../springcode-agents`. Never touch `../springcode`.

## Global constraints
- Read opencode's agent and skill files unchanged. Never write opencode's files.
- Every prompt and tool description lives in `prompts/` (embedded). A tool whose description is built dynamically (`subagent`, `skill`) starts from a `.txt` template and gets its list appended.
- Nothing is sent to a model without being counted. The parent's breakdown includes the `subagent` and `skill` tool defs. Sub-agent tokens are shown separately and never added to the parent's context.
- The UI never blocks `Update`. Sub-agents run in goroutines, and their events reach the UI through the existing event bridge, tagged with the sub-agent ID.
- Never unload a model. Load only after the user says y.
- No new dependencies. YAML front matter is parsed with `gopkg.in/yaml.v3`, the only allowed addition.
- Exact texts:
  - Background result message: `<background-result agent="NAME" id="ID">REPORT</background-result>`
  - Chat row: `◆ NAME · DESCRIPTION · N calls · TOK tok · DUR · STATE`, where STATE is `queued` / `waiting for model` / `running` / `done` / `failed: …` / `cancelled`
  - Load prompt: `load MODEL on PROVIDER? y/n`
  - Permission label: `NAME wants to ACTION RESOURCE`
  - Steps-exhausted request: `prompts/agent_report.txt`, whose text is: `You have used all your steps. Stop calling tools and write your final report now: what you did, what you found, what is left.`

## Review focus
1. The parent is cancelled (ctrl+c or esc) while sub-agents run. Those started by the main model are cancelled. `@` launches keep running. Nothing leaks: every goroutine ends, and every session file is closed.
2. Two sub-agents finish while the parent is mid-request. Both results arrive at the next request, in completion order, with nothing lost or duplicated.
3. A sub-agent's model is on another provider, or isn't loaded. It shows `waiting for model`, and declining fails only that agent.
4. A malformed agent file or SKILL.md (bad YAML, or a missing description) shows one note, `skipped agents/x.md: …`, and never stops startup.
5. A permission prompt arrives from a sub-agent while another one, or the parent's, is showing. The prompts queue one at a time, and none is lost.

---

### Task 1: Agent definitions (`internal/agents`)
**Files:**
- Create `internal/agents/agents.go` and `agents_test.go`, plus `testdata/`
- Modify `internal/config/config.go` to carry the raw `agents`/`agent` blocks and `subagents.maxParallel`

**Interfaces:**
- `type Def struct { Name, Description, Mode, Model, Prompt string; Tools map[string]bool; Permission map[string]string; Steps int; Temperature *float64; Disable, Hidden bool; Source string }`
- `func Load(opts LoadOptions) ([]Def, []error)`, where `LoadOptions{OpencodeGlobal, SpringGlobal, ProjectDir, Source string; Blocks []map[string]json.RawMessage}`. Blocks are in config file order. The result is sorted by name. The errors are one per skipped file.
- `func (d Def) IsPrimary() bool` and `func (d Def) IsSub() bool`. The defaults are `Mode` = "all" and `Steps` = 25.

**Steps:**
- [ ] Write the failing tests:
  - `TestLoadMarkdown`: the owner's muse.md shape. The front matter is parsed and the body becomes the prompt.
  - `TestPrecedence`: the config block beats a project file, which beats a global file.
  - `TestConfigSourceFilters`
  - `TestFilePrompt`: `{file:./p.txt}` is relative to the file.
  - `TestBadYAMLSkipped`: gives one error, and the other agents still load.
  - `TestMissingDescriptionSubagentSkipped`
  - `TestDisableDrops`
  - `TestV1AgentBlock`
- [ ] Run `go test ./internal/agents/` and confirm it fails.
- [ ] Implement.
- [ ] Run the tests and confirm they pass.
- [ ] Commit `feat(agents): load agent definitions from md files and config`.

### Task 2: Skills discovery and the `skill` tool (`internal/skills`)
**Files:**
- Create `internal/skills/skills.go`, `tool.go` and tests
- Create `prompts/tools/skill.txt` and `skill.schema.json`
- Modify `internal/config` for `skills.paths`, `skills.claude` and `skills.disabled`

**Interfaces:**
- `type Skill struct { Name, Description, Dir, Source string }`
- `func Discover(opts DiscoverOptions) ([]Skill, []error)`
- `func NewTool(list []Skill) tool.Tool`. Its name is `skill`. It implements `tool.Sourcer` and returns "skills". Its description is the template plus `\n- name: description` lines. `Run` returns the body plus `files:` and the relative paths, capped by `tool.Cap`. An unknown name gives the error `unknown skill "x"; available: a, b`.

**Steps:**
- [ ] Write the failing tests:
  - `TestDiscoverOrderAndOverride`
  - `TestClaudeDirsToggle`
  - `TestDisabledExcluded`
  - `TestBadSkillSkipped`
  - `TestSkillToolRun`: body plus a files list.
  - `TestSkillToolUnknown`
  - `TestSkillDescriptionListsSkills`
  - `TestSkillCountedUnderSkills`: Measure's ToolsBy has `skills`.
- [ ] Run `go test ./internal/skills/` and confirm it fails.
- [ ] Implement.
- [ ] Run the tests and confirm they pass.
- [ ] Commit `feat(skills): discover SKILL.md folders, skill tool`.

### Task 3: Child agents and the `subagent` tool (`internal/agent`)
**Files:**
- Create `internal/agent/runner.go`, `subagent_tool.go` and tests
- Create `prompts/tools/subagent.txt` and `.schema.json`, and `prompts/agent_report.txt`
- Modify `internal/session` to add `Meta.Parent`

**Interfaces:**
- `type Runner struct{...}`, created by `NewRunner(RunnerOptions{Defs []agents.Def; Parent *Agent; Store session.Store; MaxParallel int; Resolve func(modelRef string) (provider.Provider, string, error); Ensure func(ctx context.Context, modelRef string) error})`
- `func (r *Runner) Start(ctx context.Context, def, description, prompt, sessionID string, fromModel bool) (id string, err error)`
- `func (r *Runner) Events() <-chan SubEvent`, where `type SubEvent struct { ID, Agent string; Ev Event }`. It adds `SubStateEvent{ID, State, Err}` and `SubDoneEvent{ID, Report string; FromModel bool}`.
- `func (r *Runner) TakeResults() []provider.Message`. It drains finished reports as background-result user messages, in completion order.
- `func (r *Runner) CancelFromModel()`
- Child agent: it has its own Registry, which is builtins plus skill, minus `subagent`, filtered by `Def.Tools`, plus MCP `Extra`. It also has its own Rules (the parent rules overlaid with `Def.Permission`), its own session, and a system prompt equal to `SystemPrompt(dir)` plus `"\n\n" + Def.Prompt`. A steps counter forces the report request.
- The parent `Agent` gets `Runner *Runner`. At the start of every request, `loop` appends `Runner.TakeResults()` to the history before measuring.

**Steps:**
- [ ] Write the failing tests:
  - `TestSubagentToolReturnsRunning`
  - `TestSubagentReportDelivered`: the parent's next request body contains the background-result message.
  - `TestTwoResultsOrderedOnce`
  - `TestNoNestedSubagentTool`
  - `TestStepsLimitForcesReport`
  - `TestParentCancelStopsModelLaunched`
  - `TestAtLaunchSurvivesParentCancel`
  - `TestMaxParallelQueues`
  - `TestFollowUpSessionID`
  - `TestChildPermissionsOverlay`
  - `TestNoGoroutineLeak`, which compares `runtime.NumGoroutine` after everything has ended
  - `TestChildSessionParent`
- [ ] Run `go test ./internal/agent/` and confirm it fails.
- [ ] Implement.
- [ ] Run the tests and confirm they pass.
- [ ] Commit `feat(agent): background sub-agents, subagent tool, results to parent`.

### Task 4: LM Studio model check and load (`internal/lmstudio`)
**Files:**
- Create `internal/lmstudio/lmstudio.go` and tests

**Interfaces:**
- `func Loaded(ctx, baseURL, apiKey string) (map[string]bool, error)`
- `func Load(ctx, baseURL, apiKey, modelID string) error`. It POSTs `/api/v1/models/load` and waits up to 15 minutes.
- `func IsLMStudio(ctx, baseURL, apiKey string) bool`. This is true when `GET /api/v1/models` answers in the LM Studio shape. Cache the answer per base URL.
- Reuse `provider.OneLine` for errors.

**Steps:**
- [ ] Write the failing tests against an httptest LM Studio:
  - `TestLoadedParses`
  - `TestLoadPosts`
  - `TestNotLMStudio`
  - `TestTunnel530OneLine`
  - `TestLoadNeverCallsUnload`
- [ ] Run them and confirm they fail.
- [ ] Implement.
- [ ] Run them and confirm they pass.
- [ ] Commit `feat(lmstudio): check and load models`.

### Task 5: UI for sub-agents, `@`, permissions and primary agents
**Files:**
- Create `internal/ui/agents.go` and `internal/ui/sections/agents.go`, plus tests
- Modify `app.go`, `chat.go`, `dialogs.go`, `statusbar.go`, `commands.go` and `cmd/spring/main.go` (wiring)

**Behaviour:**
- **Agent rows:** a sub-agent row is a collapsible `itemAgent` holding a nested `chat`. It renders the exact row text above, and expands to the nested transcript, indented by 4.
- **`@` picker:**
  - `@` at the start of the input opens a picker of sub-agents that are not hidden. It filters as you type, and tab completes.
  - On enter, `@name rest` calls `Runner.Start(…, fromModel=false)` and adds a row.
  - An unknown `@name` gives the note `unknown agent @name`, and nothing is sent.
- **Permission queue:** `PermissionEvent` from any source goes into a FIFO. The dialog shows the head, labelled for sub-agents, and the next one shows after an answer.
- **Load prompt:** the y/n uses the same queue.
- **Tab:** cycles BUILD → PLAN → the primary agents. Choosing a primary agent sets the parent's model, prompt, tools and rules for the next turn. The pill shows the name.
- **Auto-turn:** when a model-launched sub-agent finishes while the parent is idle, a new parent turn starts with no user text. The results go in through `TakeResults`.
- **Sidebar and status bar:** the `agents` sidebar section lists the sub-agents. The status item shows `agents R/T`.
- **Skills wiring:** the `skill` tool is added in main, along with the `/skills` view (space toggles, and the change is saved to `skills.disabled`). Discovery errors become notes.

**Steps:**
- [ ] Write the failing tests:
  - `TestAgentRowRendersAndExpands`
  - `TestAtPickerFilters`
  - `TestAtLaunchesDirect`
  - `TestUnknownAtNotSent`
  - `TestPermissionQueueFIFO`
  - `TestSubPermissionLabel`
  - `TestTabCyclesPrimaryAgents`
  - `TestAutoTurnOnModelLaunchedResult`
  - `TestNoAutoTurnForAtLaunch`
  - `TestAgentsSectionAndStatus`
  - `TestSkillsViewToggleSaves`
  - `TestLoadPromptYes`
  - `TestLoadPromptNoFailsAgent`
- [ ] Run `go test ./internal/ui/...` and confirm it fails.
- [ ] Implement.
- [ ] Run the tests and confirm they pass.
- [ ] Commit `feat(ui): sub-agent rows, @ launches, permission queue, primary agents, /skills`.

### Task 6: End-to-end test and README
**Steps:**
- [ ] Add `TestPrintSubagentEndToEnd` in `cmd/spring`, using a mock server with two models. The parent calls `subagent`, the child answers, and the parent's second request contains the background-result. In `--print` mode, the run waits for the sub-agents before exiting.
- [ ] Update the README:
  - Add "Agents" and "Skills" sections covering the folders table, the file examples (muse.md, a SKILL.md), `@name`, Tab, `/skills`, `subagents.maxParallel` and `skills.*`.
  - Update "What's next".
- [ ] Run `go vet ./... && go test -race ./...` and `go build -o spring ./cmd/spring`.
- [ ] Commit `docs: agents and skills; e2e test`.
