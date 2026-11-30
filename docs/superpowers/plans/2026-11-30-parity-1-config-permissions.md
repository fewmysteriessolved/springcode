# Parity project 1: config and permissions — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** an opencode config file means the same in springcode, no permission rule is ignored, and the user can switch between auto and manual approval.

**Architecture:** `internal/permission` becomes an ordered rule list (last match wins) over mode defaults. Tools describe a call as a list of `permission.Request`s; `internal/shellscan` produces them for shell commands. `internal/config` reads rules in file order from every discovered file and skips other bad values with notes.

**Tech Stack:** Go 1.27, Bubble Tea, hujson, yaml.v3, `mvdan.cc/sh/v3`.

**Spec:** `docs/superpowers/specs/2026-11-30-opencode-parity-1-3-design.md` § Project 1. Reference (read-only): `../opencode-ref/packages/core/src/{permission/policy.ts,util/wildcard.ts,shell/parse.ts,file-access.ts,config/plugin/agent.ts}`.

**Branch:** `feat/opencode-parity`.

## Global Constraints

- The only new dependency is `mvdan.cc/sh/v3` (v3.14.1).
- springcode never writes opencode's files.
- A malformed permission rule, or an invalid `approval` value, stops startup with exit 2, naming file and key. JSON syntax errors and a bad `configSource` stay fatal as today. Any other bad value is skipped with a note.
- The built-in tool definitions sent to the model don't change.
- PLAN: `edit` and `write` stay hidden; shell and MCP always ask, whatever rules, modes or "always" answers say.
- A `deny` is never overridden by an "always" answer.
- `.claude` folders are never read for skills.
- Tests use temp dirs and the mock server. Every task ends with `go vet ./... && go test ./...` passing.
- Commits end with the session's attribution line.

## Review Focus

1. The model writes `./.env`, `sub/../.env` or an absolute path to it → same decision as `.env` (Task 4).
2. A command spans lines or hides its name (`'rm' x`, `/bin/rm x`, `sudo -u bob rm x`, `FOO=1 rm x`) → `rm *: deny` still blocks it (Task 3).
3. Two springcode processes save "always" answers at once → both are kept (Task 6).
4. springcode starts in a subfolder of a repo → sibling folders are inside; rules are relative to the subfolder (Task 4).
5. The user switches to manual while a turn and sub-agents run → the next call of each asks (Task 5).

## File map

| File | Responsibility |
|---|---|
| `internal/permission/rule.go` | `Rule`, `Effect` values, `RuleError`, wildcard match, home expansion |
| `internal/permission/permission.go` | `Rules`: layers, modes, decisions, session grants (rewritten) |
| `internal/permission/saved.go` | project "always" answers on disk |
| `internal/shellscan/` | shell command → commands, save prefixes, folders |
| `internal/project/project.go` | working dir, repo root, inside test, resource names, dirs upwards |
| `internal/config/rules.go` | ordered rules from JSON |
| `internal/config/discover.go` | config file list, `{file:}` expansion |
| `internal/agents/agents.go` | merged definitions, ordered rules |
| `internal/ui/approval.go`, `internal/ui/permissions.go` | auto/manual; `/permissions` dialog |

---

### Task 1: Ordered rules engine

**Files:** Create `internal/permission/rule.go`, `rule_test.go`. Rewrite `permission.go`, `permission_test.go`. Existing callers keep compiling through a temporary `func FromMap(map[string]string) []Rule` (sorted keys; removed in Task 2).

**Produces:**
```go
type Rule struct{ Action, Resource, Effect, Source string } // Source: file, "" for defaults
type RuleError struct{ File string; Line int; Key, Msg string } // Error(): "file:line: key: msg"
func Match(s, pattern string, ignoreCase bool) bool
func NormalizeAction(string) string // bash→shell, write|patch|apply_patch→edit, task→subagent
func ExpandHome(r Rule, home string) Rule

type Request struct {
    Action    string
    Resources []string
    Save      []string // what "always" persists; nil: session only
    Inner     bool     // only non-universal configured rules apply; no match means allow
    DenyOnly  bool     // only a deny counts
    NoAlways  bool
}
type Mode struct{ /* atomic */ }           // zero value = auto
func (m *Mode) Manual() bool; func (m *Mode) SetManual(bool)
type Set struct{ Global, Project []Rule; Switches map[string]Rule } // keyed by action
type Saver interface{ Rules() []Rule; Add([]Rule) error }          // Task 6; nil allowed
func NewRules(m *Mode, s Set, saved Saver) Rules
func (r Rules) With(extra []Rule) Rules     // shares Mode and Saver, not session grants
func (r Rules) Decide(reqs ...Request) Decision
type Decision struct{ Effect string; Asks []Request; By Rule }
func (r *Rules) Always(asks []Request) error // Save → Saver.Add; others → session grant
func (r *Rules) SetSwitch(action, effect string)
func (r Rules) Switch(action string) (effect, source string) // deciding rule for resource "*"
func (r Rules) HasDeny(action string) bool   // any configured deny that can match the action
func (r Rules) Mode() *Mode
```

Semantics:
- Evaluation order, last match wins: mode defaults, `Set.Global`, `Set.Project`, each `With` in turn. No match → `ask`.
- A switch is inserted after the last **universal** global rule matching its action, or before all global rules when there is none. Universal resource: one or more `*`, optionally followed by ` *`.
- Auto defaults: `* * allow`; `read *.env ask`; `read *.env.* ask`; `read *.env.example allow`.
- Manual defaults: `* * ask`; `read|glob|grep|list|skill|subagent * allow`; then the same three `.env` rules.
- Across resources and requests: deny > ask > allow. `Asks` holds the requests that came out `ask`.
- Saved rules and session grants only turn `ask` into `allow`. A session grant is per action and covers every resource; `edit` covers `write`. `NoAlways` requests ignore grants.
- `Match`: `\`→`/`; `*`→any text including `/` and newlines; `?`→one character; pattern ending ` *` also matches without arguments; anchored. Actions `read`, `edit`, `external_directory` ignore case on darwin.
- `ExpandHome`: only for those three actions; `~`, `$HOME`, and their `/…` forms.
- Copies share maps and lock, as today (`TestRulesConcurrentSetDecide` stays).

- [ ] **Step 1: Write failing tests**
  - `TestMatch` table: (`rm -rf x`,`rm *`)✓ (`rm`,`rm *`)✓ (`rmdir x`,`rm *`)✗ (`a/b/.env`,`*.env`)✓ (`.env`,`*.env`)✓ (`a\nb`,`*`)✓ (`a.b`,`a?b`)✓ (`axb`,`a.b`)✗
  - `TestLastMatchWins`: `[shell * ask][shell git * allow][shell git push * deny]` → `ls` ask, `git status` allow, `git push x` deny
  - `TestDefaults` for both modes, every row of the spec's table (`.env`, `.env.local`, `.env.example`, `external_directory`, an MCP action `github_search`)
  - `TestDenyBeatsAskBeatsAllow` over two resources and over two requests
  - `TestGrantNeverBeatsDeny`, `TestGrantSettlesAsk`, `TestSavedSettlesAskOnly` (fake Saver)
  - `TestSwitchPlacement`: global `[shell * ask][shell rm * deny]`, `SetSwitch("shell","allow")` → `ls` allow, `rm x` deny; global `[shell rm * deny]` alone → same; project `[shell * ask]` → `Switch("shell")` returns `ask` and that file
  - `TestWithAppends`, `TestWithDropsGrants`, `TestModeSharedAcrossWith`
  - `TestInner`: `Inner` `rm x` is allow under manual defaults, ask under a configured `rm * ask`, deny under `rm * deny`; a configured `* * deny` does not apply to it
  - `TestHasDeny`: false for defaults; true for `shell rm * deny` and for `* foo deny`
  - `TestIgnoreCase` (darwin only), `TestExpandHome` (shell rule untouched)
- [ ] **Step 2:** `go test ./internal/permission` → FAIL (undefined)
- [ ] **Step 3: Implement** the two files; adapt callers with `NewRules(new(Mode), Set{Global: FromMap(cfg.Permission)}, nil)` and `Decide(Request{Action: a, Resources: []string{r}}).Effect`. Update existing tests in `agent`, `ui`, `cmd/spring` that relied on ask-by-default by setting `Mode.SetManual(true)`.
- [ ] **Step 4:** `go vet ./... && go test ./...` → ok
- [ ] **Step 5:** commit `feat(permission): ordered rules, auto and manual defaults`

### Task 2: Read every rule form, in order

**Files:** Create `internal/config/rules.go`, `rules_test.go`. Modify `config.go`, `spring.go`, `save.go`, `cmd/spring/main.go`, `internal/ui/settings.go`.

**Consumes:** Task 1 types.

**Produces:**
```go
// RulesFrom reads tools, permission and permissions of one JSON object, in that order.
func RulesFrom(file string, obj []byte) ([]permission.Rule, error) // *permission.RuleError
// Config.Permission is replaced by:
Config.Permissions permission.Set
func SetSwitch(v *hujson.Value, action, effect string) error // replaces SetPermission
```

- Walk the hujson value, not a Go map: key order is kept. Strings go through `ExpandEnv`. `RulesFrom` applies `ExpandHome`, so agent rules get it too.
- `permission: "x"` → `* * x`; `{k:"x"}` → `k * x`; `{k:{p:"x"}}` → `k p x`; `tools: {k:bool}` → allow/deny. Keys through `NormalizeAction`. `permissions` items keep their action name except the renames in `NormalizeAction`.
- `RuleError` for: an effect other than allow/ask/deny; a missing or non-string field; a wrong type for the whole key.
- In a **springcode** file, when one `permission` object has string values for both `edit` and `write`, they become one `edit` rule with the stricter effect, at the later position.
- In the **global springcode file**, string values under `permission` and a `"*"` entry inside a map there become `Set.Switches` instead of ordinary rules; patterned entries stay rules. Project files → `Set.Project`; global files → `Set.Global`.
- `SetSwitch`: string value or absent → set the string; an object → set its `"*"` first in the object, keeping patterns and comments; `shell` is written as `bash`; `edit` also removes a string `write`. A bare-string `permission` becomes an object with `"*"` holding the old value before the new key.
- `/config` rows: `Approve edit`, `Approve shell`. When `Rules.Switch` reports a project file the row shows `ask (set by opencode.json)` and the toggle only notes `set by <file>; not changed`.
- Remove `FromMap`.

- [ ] **Step 1: Write failing tests**
  - `TestRulesOrder`: `{"permission":{"bash":{"*":"ask","rm *":"deny","git *":"allow"}}}` keeps that order; with `permissions` and `tools` in the same file the order is tools, permission, permissions
  - `TestRulesNormalizeNames`, `TestBareStringCoversRead` (spec case 3), `TestV2PermissionsDeny` (case 1), `TestPatternMap` (case 2)
  - `TestMalformedRuleIsFatal` table: effect `"alow"`, `permissions: {}`, item without `resource`, `bash: 3` → `errors.As(*RuleError)` with file and key
  - `TestSpringEditWriteStricter`, `TestSpringGlobalSwitches`, `TestSetSwitchKeepsPatternsAndComments`
  - `TestFileOrder`: project rule beats global
  - cmd: `TestMalformedRuleExit2`; `TestPrintDenyRule`: mock calls shell `rm x` under `permissions` deny → the tool message is `denied by config`
  - ui: `TestConfigRowSetByProject`; update `TestConfigCyclePermission` for the two rows
- [ ] **Step 2:** `go test ./internal/config ./internal/ui ./cmd/spring` → FAIL
- [ ] **Step 3: Implement**
- [ ] **Step 4:** `go vet ./... && go test ./...` → ok
- [ ] **Step 5:** commit `feat(config): read every opencode permission form in order`

### Task 3: Shell command analysis

**Files:** Create `internal/shellscan/shellscan.go`, `prefix.go`, `shellscan_test.go`. Modify `go.mod`, `go.sum`, `prompts/CREDITS.md` (prefix table from opencode, MIT).

**Produces:**
```go
type Command struct{ Text, Save string; Inner []string }
type Result struct{ Commands []Command; Paths []string; Opaque string } // Opaque: reason, "" when analysed
func Scan(command string) Result
```

- Parse with `syntax.NewParser(syntax.Variant(syntax.LangBash))`; walk every `*syntax.CallExpr`, including chains, pipes, subshells, loops, function bodies and command/process substitutions.
- `Text` is the source of the call without leading assignments. An assignment-only statement gives no command, but its substitutions are walked.
- `Save` is the first words by `prefix.go` plus ` *`. Port the `ARITY` table and longest-match lookup from `parse.ts`; a command not in the table uses one word.
- `Inner` holds other spellings of the same call: unquoted literal words joined by one space when that differs from `Text`; that text with the command's base name; and, for wrappers `sudo doas env command builtin exec nohup nice time timeout stdbuf xargs watch`, every suffix starting at a later non-flag, non-assignment word. `find … -exec|-execdir|-ok` adds the words after it.
- `sh|bash|zsh|dash -c '<literal>'` (also behind wrappers): scan the string and append its commands and paths.
- `Opaque` when: parse error; a command name that is not fully literal; `eval`; `alias`; `source` or `.`; `-c` with a non-literal string; a shell with no script argument (reads stdin).
- `Paths`: literal words that are absolute, start with `~`, or contain a `..` element; the target of `cd`/`pushd`; redirect targets. `/dev/null|stdin|stdout|stderr|tty` are left out.

- [ ] **Step 1: Write failing tests**
  - `TestScanCommands` table of `Text`s: `cd /tmp && rm -rf b` → [`cd /tmp`,`rm -rf b`]; `a | b; c &` → 3; `$(rm x)` inside `echo` → both; `for f in *; do rm $f; done` → `rm $f`; `sh -c 'rm x; ls'` → includes `rm x`,`ls`; two lines → 2; `FOO=1 rm x` → `rm x`; a heredoc to `cat` → only `cat`
  - `TestInner`: `'rm' x`, `r\m x`, `/bin/rm x`, `sudo -u bob rm x`, `env A=1 rm x`, `xargs rm`, `find . -exec rm {} ;` each have an Inner starting `rm`
  - `TestSave`: `git commit -m x`→`git commit *`; `npm run test`→`npm run test *`; `rm -rf x`→`rm *`; `docker compose up -d`→`docker compose up *`
  - `TestOpaque`: `eval "$x"`, `$cmd x`, `bash -c "$x"`, `curl x | sh`, `alias a=rm`, `. ./f`, `if then` → reason set; `bash script.sh` → not opaque
  - `TestPaths`: `cat /etc/hosts ~/x ../y z > /tmp/o 2>/dev/null` → `/etc/hosts ~/x ../y /tmp/o`
- [ ] **Step 2:** `go get mvdan.cc/sh/v3@v3.14.1 && go test ./internal/shellscan` → FAIL
- [ ] **Step 3: Implement**
- [ ] **Step 4:** `go test ./internal/shellscan` → ok
- [ ] **Step 5:** commit `feat(shellscan): commands, prefixes and folders of a shell command`

### Task 4: Project boundary and per-call requests

**Files:** Create `internal/project/project.go`, `project_test.go`, `internal/tool/requests_test.go`. Modify `internal/tool/*.go`, `internal/skills/tool.go`, `internal/agent/{agent,runner,subagent_tool}.go`, `internal/mcp/tool.go`, `internal/ui/dialogs.go`, `cmd/spring/main.go`.

**Produces:**
```go
type Project struct{ Dir, Root string }         // Root == Dir without a .git above
func Find(dir string) Project                   // nearest ancestor with .git (file or folder)
func (p Project) Inside(abs string) bool        // in Dir or Root; Root "/" never counts
func (p Project) Resource(abs string) string    // slash path relative to Dir inside, absolute outside
func (p Project) Up() []string                  // Dir … filesystem root, nearest first
// tool:
type Context struct{ Dir string; Project project.Project; Ctx context.Context }
Requests(c Context, args json.RawMessage) ([]permission.Request, error) // replaces Permission
// agent:
PermissionEvent{ID, Action, Resource string; Asks []permission.Request; Preview string; Reply chan<- bool}
Agent.Project project.Project
```

- Paths: expand `~`, join with Dir, `filepath.Clean`, then `Resource`. Lexical, as opencode.
- A path outside adds `external_directory`, resource `<dir>/*` (the folder itself for a directory, else its parent), before the main request.
- read: `read`. list: `list` plus `read` with `DenyOnly`. edit and write: `edit` plus `read` with `DenyOnly`. glob and grep: the pattern as resource, plus the path's `external_directory`. skill, subagent: the name. MCP: the tool name, `*`.
- shell, analysed: one `external_directory` for workdir and `Paths` outside; one `shell` with every `Text` and their `Save`s; one `shell` with every `Inner`, `Inner: true`.
- shell, opaque: when `Rules.HasDeny("shell")`, refuse with exactly `This command can't be checked against your shell deny rules (<reason>). Rewrite it without eval or other dynamic execution.` Otherwise `external_directory *` and `shell <whole text>`, both `NoAlways`. The agent makes this choice; `Requests` returns the opaque reason in `*tool.OpaqueError{Reason, Requests}`.
- A `Requests` error for bad arguments becomes the tool's error, with no prompt.
- `runOne` calls `Decide(reqs...)`; the PLAN override stays after it. The event's `Action`/`Resource` are the last ask's, resources joined with `; `.

- [ ] **Step 1: Write failing tests**
  - project: `TestFindRepo` (`.git` folder and file), `TestNoRepo`, `TestInsideSibling` (start in `repo/a`: `repo/b/x` inside, resource `../b/x`), `TestUp`
  - requests: `TestSameFileSameResource` for `.env`, `./.env`, `sub/../.env`, absolute, `~/…`; `TestOutsideAddsExternal`; `TestEditChecksReadDeny`; `TestListChecksReadDeny`; `TestShellRequests`
  - agent: `TestShellChainDenied` (`cd x && rm -rf y` under `rm * deny`), `TestSudoRmDenied`, `TestOpaqueBlockedWithDeny` (exact text), `TestOpaqueAllowedWithoutDeny` (auto), `TestPlanShellStillAsks` (auto and with a grant), `TestExternalAsksInManual`
- [ ] **Step 2:** `go test ./internal/project ./internal/tool ./internal/agent` → FAIL
- [ ] **Step 3: Implement**
- [ ] **Step 4:** `go vet ./... && go test ./...` → ok
- [ ] **Step 5:** commit `feat(tool): permission requests per call, project boundary, shell checks`

### Task 5: Auto and manual mode

**Files:** Create `internal/ui/approval.go`, `approval_test.go`. Modify `internal/config/spring.go`, `cmd/spring/main.go`, `internal/ui/{app,commands,statusbar}.go`, `internal/ui/panel/panel.go`.

**Produces:** `Spring.Approval string` (`auto`|`manual`, default `auto`); flags `--auto`, `--manual`; commands `/auto`, `/manual`; `panel.State.Manual bool`.

- One `*permission.Mode` is made in `main.go` and shared by the main agent and every sub-agent through `With`.
- Flag beats config. Both flags: exit 2, `use --auto or --manual, not both`. Any other `approval` value: fatal error naming file and key.
- shift+tab toggles in every state, except under an armed prompt or an open dialog, including while a turn runs. Note: `manual: asks before edits, commands and MCP tools` / `auto: only your ask rules and .env files ask`.
- The status bar's `mode` item reads `BUILD AUTO` or `BUILD MANUAL`.
- A prompt already showing stays until answered.

- [ ] **Step 1: Write failing tests**
  - `TestShiftTabToggles`, `TestToggleWhileRunning`, `TestTogglePromptStays`, `TestStatusShowsApproval`, `TestHelpListsApproval`
  - config: `TestApprovalKey`, `TestBadApprovalFatal`
  - agent: `TestSwitchToManualAsksNextCall`: two tool calls in one turn, switched between them, main agent and sub-agent
  - cmd: `TestPrintAutoRunsShell`, `TestPrintManualRefusesShell` (tool message `user denied permission`), `TestBothFlagsExit2`
- [ ] **Step 2:** `go test ./...` → the new tests FAIL
- [ ] **Step 3: Implement**
- [ ] **Step 4:** `go vet ./... && go test ./...` → ok
- [ ] **Step 5:** commit `feat: auto and manual approval mode`

### Task 6: Saved "always" answers and `/permissions`

**Files:** Create `internal/permission/saved.go`, `saved_test.go`, `internal/ui/permissions.go`, `permissions_test.go`. Modify `internal/ui/{dialogs,commands}.go`, `internal/agent/runner.go`, `cmd/spring/main.go`.

**Produces:**
```go
func OpenSaved(dataDir, root string) (*Saved, error) // <dataDir>/permissions/<sha1(root)[:12]>.json, mode 0600
func (s *Saved) Rules() []Rule                       // effect allow; implements Saver
func (s *Saved) Add([]Rule) error
func (s *Saved) Remove(Rule) error
func (r *Runner) Always(id string, asks []permission.Request) error // replaces Runner.Allow
```

- `Add` and `Remove`: flock `<file>.lock`, reload, change without duplicates, write to a temp file, rename. An unreadable file gives no rules and an error shown as a note; it is never overwritten.
- Dialog line: shell with `Save`: `[a] always in this project: git commit *, ls *`; other actions: `[a] always this session`; any ask with `NoAlways`: no `[a]`, and the key does nothing.
- A failed save allows the call once and notes the error.
- `/permissions` ("saved always answers"): lists them, `d` removes, esc closes; empty: `no saved answers in this project`.

- [ ] **Step 1: Write failing tests**
  - `TestSavedRoundTrip` (and mode 0600), `TestSavedTwoProcesses` (two `Saved` on one file, interleaved `Add`s, both kept), `TestSavedCorruptKept`, `TestSavedPerRoot`
  - ui: `TestAlwaysShellShowsPrefix`, `TestAlwaysShellPersists` (new `OpenSaved` sees it), `TestAlwaysEditSessionOnly`, `TestNoAlwaysWhenOpaque`, `TestPermissionsDialogRemove`
  - agent: `TestSubagentSharesSavedNotSession`
- [ ] **Step 2:** `go test ./internal/permission ./internal/ui ./internal/agent` → FAIL
- [ ] **Step 3: Implement**
- [ ] **Step 4:** `go vet ./... && go test ./...` → ok
- [ ] **Step 5:** commit `feat: saved always answers per project, /permissions`

### Task 7: Config discovery and tolerant loading

**Files:** Create `internal/config/discover.go`, `discover_test.go`. Modify `config.go`, `spring.go`, `internal/skills/skills.go`, `cmd/spring/main.go`, `internal/ui/dialogs.go`.

**Consumes:** `project.Project.Up()`.

**Produces:**
```go
func ParseModelRef(s string) (ref, variant string) // "a/b#high" → "a/b","high"
Config.Variant string
Config.Notes []string
skills.DiscoverOptions.ProjectDirs []string // replaces ProjectDir; farthest first
```

- File order, lowest to highest: opencode global; springcode global; every `opencode.json` then `opencode.jsonc`, farthest folder first; every `.opencode/opencode.json(c)`, farthest first; every `springcode.json(c)`, farthest first. A global file met again on the walk is used once, as global. `configSource` filters as today.
- `{file:path}` in any string, relative to its file, `~/` expanded, content trimmed. Missing or unreadable → empty, and a note `<config>: cannot read <path>`. MCP `AuthRef` keeps the raw reference.
- `model`: string or `{providerID, model, variant}`, here and in `-m`. A variant adds the note `model variant "high" is not applied yet`.
- `skills`: an array means extra paths; `http(s)://` entries are skipped with a note; the object form is unchanged. Arrays from several files add up.
- Each other top-level key, provider, model entry and MCP server is decoded alone; a failure is the note `<file>: skipped <key>: <reason>`.
- Notes show in the chat at startup; with `--print` on stderr.
- Skills are read from `.opencode/skills` and `.springcode/skills` of every folder upwards, nearest winning.

- [ ] **Step 1: Write failing tests**
  - `TestSkillsArray` (spec case 4), `TestModelObject` (5), `TestModelVariant` (6), `TestFileRef` (7, plus missing, `~/`, trimmed), `TestParentConfig` (8), `TestNearestWins`, `TestDotOpencodeDir`, `TestGlobalOnce`
  - `TestBadValueSkipped`: `{"model":3,"providers":{"x":5,"ok":{…}},"mcp":{"m":7}}` → `ok` loads, three notes
  - `TestSourceFiltersParents`, skills `TestParentSkills`
  - cmd: `TestNotesOnStderrInPrint`, `TestVariantFlag`
- [ ] **Step 2:** `go test ./internal/config ./internal/skills ./cmd/spring` → FAIL
- [ ] **Step 3: Implement**
- [ ] **Step 4:** `go vet ./... && go test ./...` → ok
- [ ] **Step 5:** commit `feat(config): parent folders, {file:}, model forms, tolerant loading`

### Task 8: Merged agents, BUILD and PLAN agents, temperature

**Files:** Modify `internal/agents/agents.go`, `agents_test.go`, `internal/config/config.go`, `internal/provider/{provider,openai}.go`, `internal/agent/{agent,runner}.go`, `internal/ui/agents.go`, `cmd/spring/main.go`, and their tests.

**Produces:**
```go
Def.Rules []permission.Rule                   // replaces Def.Permission
LoadOptions.ProjectDirs []string              // replaces ProjectDir; farthest first
Def.IsBuiltin() bool                          // name is build or plan, any case
provider.Request.Temperature *float64         // sent as "temperature" when not nil
Agent.Temperature *float64
func ApplyDef(ag *agent.Agent, d agents.Def)  // package ui: prompt, rules, steps, temperature, tools
```

- `Config.AgentBlocks` takes each block's raw bytes from the standardized JSON, so nested order survives. Front matter rules are read through `yaml.Node`. Both go through `RulesFrom`.
- Files: `agent/` and `agents/`, all folders below, in the global folders and every `.opencode` upwards. The name is the path below that folder without `.md`, or front matter `name`.
- Merge by name in the existing source order: a field that is set replaces; rules append; `tools` merge per key; `disable`/`disabled` drops what came before. Mode, steps and description are checked after merging.
- `system` is the same as `prompt`; `permissions` as `permission`. `model` accepts object and variant.
- A `RuleError` in any agent stops startup with exit 2. Other errors stay notes.
- `build`/`plan`: `disabled`, `hidden` and `mode` are ignored with a note. They are never offered for `@` or to the model. Their settings apply when BUILD or PLAN is entered, at startup and in `--print` (BUILD). Model order: `-m`, then the agent's model, then the config model. With no `steps` set they have no limit, unlike other agents' 25.
- PLAN's limits stay after the rules.
- Sub-agents start from the plain config rules, never from `agents.build`'s.

- [ ] **Step 1: Write failing tests**
  - `TestMergeFields`, `TestMergeKeepsDeny` (a project file sets only muse's model; the global deny remains), `TestDisabledThenRedefined`, `TestNestedAndSingularFolders`, `TestV2Keys` (spec case 9), `TestRuleOrderYAML` (`{"*": ask, "rm *": deny}`), `TestBadAgentRuleFatal`; update `TestPrecedence`
  - provider: `TestTemperatureSent`, `TestTemperatureOmitted`
  - ui: `TestBuildAgentApplies`, `TestPlanAgentCannotLoosen` (shell allow in `agents.plan` still asks), `TestTabRestoresBuild`, `TestBuiltinsNotOffered`
  - agent: `TestSubagentIgnoresBuildRules`
  - cmd: `TestPrintBuildAgent` (rules and prompt reach the request), `TestFlagBeatsBuildModel`
- [ ] **Step 2:** `go test ./...` → the new tests FAIL
- [ ] **Step 3: Implement**
- [ ] **Step 4:** `go vet ./... && go test ./...` → ok
- [ ] **Step 5:** commit `feat(agents): merged definitions, build and plan agents, temperature`

### Task 9: Documentation and end-to-end check

**Files:** Modify `README.md`, `internal/ui/commands.go` (help), `docs/superpowers/STATUS.md`. Create `cmd/spring/parity_test.go`.

- [ ] **Step 1: Write `TestParityConfig`**: one subtest per spec case 1–9, each running the built binary with `--print` against the mock server and asserting the request body, exit code or stderr.
- [ ] **Step 2:** `go test ./cmd/spring -run TestParityConfig` → PASS. A failure is a bug in Tasks 1–8; fix it there.
- [ ] **Step 3: README.** Replace `asking before it changes anything` with `running on its own or asking first, as you choose`. Add a short "Auto and manual" section: the spec's table, shift+tab, `--manual`, `approval`, `/permissions`, and the sentence `Rules guard against mistakes; they are not a sandbox.` State that `--print` in auto runs edits and commands unattended. `/help` lists `shift+tab auto/manual`.
- [ ] **Step 4: Measure** startup to first frame and first-request tokens on `main` and on this branch with the mock server; write both into `STATUS.md`. Tool-definition tokens must be equal.
- [ ] **Step 5:** `go vet ./... && go test ./... -count=1` → ok
- [ ] **Step 6:** commit `docs: auto and manual mode, rules; parity project 1 done`
