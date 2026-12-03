# opencode parity, projects 1–3: design

**Date:** 2026-11-30
**Branch:** `feat/opencode-parity`
**Compared with:** opencode-ref `1564bd56`, in `~/Documents/visual_code/opencode-ref` (read-only). Where this document says "as opencode", the code there settles details.
**Extends:** `2026-11-29-springcode-design.md`. That document's non-goals and anti-goals still hold; this one changes its approval defaults.

## Intent

The owner wants springcode to do what opencode does today for someone coding in a terminal, so nothing is lost by switching. The original reasons stay: own code, own interface, lean visible context, no daemon.

The whole effort is seven projects. **This document covers 1–3. Work pauses after 3** so the owner can see how far it came. The rest, in order: 4 tools; 5 commands, agents, CLI; 6 providers, MCP, Code Mode; 7 themes, keybinds, leftovers.

## Decided by the owner

- Terminal parity. No server, web or desktop client, plugins, or cloud sharing.
- Projects 1–3 in order, on a new branch, then a pause.
- Edits and shell commands are **allowed by default**.
- `CLAUDE.md` is read where there is no `AGENTS.md`. (Skills still never come from `.claude` folders.)
- **Auto mode** (default) does not ask; **manual mode** asks, like in Claude Code.
- A **Usage statistics** entry in the ctrl+p menu: tokens used, per model.
- One `/undo` goes back to the last message that started a turn (see Undo).
- The same agent defined in several files is **merged**, as opencode does. This replaces "same name replaces" in the 2026-11-29 addendum.
- `agents.build` and `agents.plan` settings apply to BUILD and PLAN.
- The approaches below.

## Approaches

| Project | Considered | Chosen and why |
|---|---|---|
| 1 Shell rules | match the whole command text (`cd x && rm -rf y` slips past); `mvdan.cc/sh` parser; port opencode's scanner (about 3,200 lines, much of it PowerShell) | **`mvdan.cc/sh`**: checks every command in a chain with little code to own |
| 2 Session storage | rewrite the file (loses history, no redo); append markers; SQLite (migration, bigger binary) | **Append markers**: nothing is lost, redo works, old sessions open |
| 3 Messages sent mid-turn | wait for the turn's end (can't steer); deliver at the next model request | **Next request**: the user can correct the model mid-task |

## Project 1: config and permissions

**Goal:** an opencode config file means the same thing in springcode, and no rule is silently ignored.

### Cases that failed on 2026-11-30 (goal 1)
1. `permissions: [...]` ignored
2. patterned `permission` maps (`bash: {"rm *": "deny"}`) ignored
3. `permission: "deny"` left `read` allowed
4. `skills: [...]` stopped startup
5. `model: {providerID, model}` stopped startup
6. `model: "a/b#high"` was an unknown model
7. `{file:path}` was sent as literal text
8. config in a parent folder was not found
9. agent keys `permissions`, `system`, `disabled` ignored, and `temperature` never sent

### What "the project" is
- For permissions: the working directory and the git repository around it. Paths in either are inside; resources are written relative to the working directory.
- For undo, snapshots and the project key of saved answers: the repository root. Modified files stay listed for the whole project.
- Without git, the project is the working directory. A root too large to snapshot (home, `/`, or past the time limit) falls back to the working directory, then to no snapshots, with the existing note.
- `AGENTS.md` search stops at the repository root. Config search continues to the filesystem root, as opencode.

### Rules
- One ordered rule list, `{action, resource, effect}`, effect `allow`/`ask`/`deny`. The **last matching rule wins**. Nothing matching means `ask`.
- Read from opencode's `permissions` list and from the older `permission` and `tools` forms (string, map, nested map). In one file the order is `tools`, `permission`, `permissions`; files add up from lowest to highest priority. Order inside a `permission` map matters, so it is kept (Go maps lose it).
- Key names map as in opencode: `bash`→`shell`, `write`/`patch`/`apply_patch`→`edit`, `task`→`subagent`. `write` is therefore governed by `edit`, and `/config` shows one `edit` row instead of two.
- Wildcards as `util/wildcard.ts`: `*`, `?`, and a trailing ` *` that also matches no arguments. File paths ignore case on macOS.
- File resources are relative to the project inside it, absolute outside it. A path outside the project also needs `external_directory`.
- Several resources in one call: deny beats ask beats allow.
- `~` and `$HOME` are expanded in `read`, `edit` and `external_directory` rules, not in shell rules.
- Agent definitions accept opencode's current keys (`permissions`, `system`, `disabled`) beside the older ones. Their rules layer on top of the global ones. Agent files are also found in nested folders and in the singular `agent/` folder.
- Definitions of one agent merge field by field, later files winning; **their rules are appended**, so a later file can't drop an earlier `deny` without saying so. `disabled` removes the agent.
- `agents.build` and `agents.plan` apply permissions, model, prompt and steps to BUILD and PLAN. PLAN's own limits (no edits, shell and MCP ask) stay on top: such a rule may tighten them, not loosen them. These two can't be disabled, hidden or made sub-agents.
- **`/config` rows** set only an action's `*` rule, placed below every patterned rule for that action, so a switch never cancels a `deny` pattern. Existing patterns and comments in the file are kept. A row decided by a project file says so instead of appearing to change. When an existing springcode file has both `edit` and `write`, the stricter one applies.

### Shell commands
- The command is parsed into its simple commands, including those inside chains, pipes, subshells, command substitutions and `sh -c` strings. Each is checked as a `shell` resource. Folders it changes into or names as arguments outside the project are checked as `external_directory`.
- A command that can't be analysed (parse error, `eval`, a command name that is a variable) is **blocked if any shell `deny` rule exists**, with a message telling the model to rewrite it. Otherwise it is checked as whole text plus `external_directory *`.
- Rules are a guard against mistakes, not a sandbox. The README says so.

### Auto and manual mode
A second setting beside BUILD/PLAN. It only picks the **default** rules; the user's rules go on top.

| | auto (default) | manual |
|---|---|---|
| read, glob, grep, list, skill, subagent | allow | allow |
| read `.env`, `.env.*` (not `.env.example`) | ask | ask |
| edit, write, shell, MCP tools | allow | ask |
| folders outside the project | allow | ask |
| a user's `deny` rule | denied | denied |
| a user's `ask` rule | asks | asks |
| a user's `allow` rule | allowed | allowed |

- Switch with **shift+tab**, `/auto` and `/manual`. `spring --manual` and `--auto` set it for one run; `"approval": "auto" | "manual"` in `springcode.jsonc` sets the default. The status bar shows `AUTO` or `MANUAL` next to the mode pill.
- Switching takes effect at the **next tool call**, mid-turn included, and for running sub-agents. A prompt already showing stays until answered.
- PLAN still hides `edit` and `write`, and shell and MCP tools still ask there, in auto too.
- `--print`: anything that would ask is refused, as today. In auto, edits and commands therefore run unattended.

### "Always" answers
- They only settle an `ask`; they never override a `deny`.
- For shell, `a` saves the command's prefix (`git commit *`, `rm *`; prefix lengths as opencode's table) **for this project, across restarts**. The dialog shows exactly what will be saved. A command that couldn't be analysed offers no `a`.
- For every other action, `a` lasts for the session.
- `/permissions` lists saved answers and removes them.
- Sub-agents share the project's saved answers; session answers stay per agent, as today.

### Config loading
- `opencode.json(c)` and `.opencode/` folders are found from the working directory **upwards**, nearest winning. `configSource` keeps its meaning; springcode's own files are found the same way.
- `{file:path}` works anywhere `{env:NAME}` does, relative to the config file. A missing file gives an empty string and a note.
- `model` accepts the object form and `provider/model#variant`. The variant is kept but not applied until project 6, with a note.
- `skills` accepts opencode's list as well as springcode's object. Skill URLs are skipped with a note.
- An agent's `temperature` is sent to the model.
- A bad value elsewhere is skipped with a note naming file and key, and doesn't stop springcode. A **malformed permission rule does stop it** (exit 2), because dropping a `deny` silently is the bug being fixed.

## Project 2: long sessions

**Goal:** a long task keeps working, and a bad turn can be taken back.

### Instructions
- **Global**, first that exists: `~/.config/springcode/AGENTS.md`, `~/.config/opencode/AGENTS.md`, `~/.claude/CLAUDE.md`. `configSource` filters the first two.
- **Project:** `AGENTS.md` in every folder from the working directory up to the project root, nearest first; in a folder without one, its `CLAUDE.md`.
- **Configured:** the `instructions` list: paths, globs, and URLs (5 s limit; a failure is a note).
- Sent in the system prompt as `Instructions from: <path>` and the text. They get **their own row in the context breakdown**. Files are re-read at the start of each turn; URLs only at startup. Sub-agents get them too.

### Compaction
- Runs automatically before a request when the context reaches the window minus the buffer. Buffer: `compaction.buffer`, else the larger of 15% and 16k tokens, but never more than 40% of the window, so small local models still work. `compaction.auto: false` turns it off.
- With an unknown window it runs only when the server rejects a request as too long. An overflow compacts and retries, aiming smaller each time (opencode's steps 85/70/50/35%), then fails with one clear line.
- The current model writes the summary (or the model of an agent named `compaction`) with opencode's template, kept as a text file in `prompts/`. The newest messages, up to 15k tokens (`compaction.keep.tokens`) and at most a quarter of the window, stay word for word. A tool call is never separated from its result. Later compactions update the earlier summary.
- `/compact` does it on demand; during a turn it waits for the turn to end.
- The chat shows one collapsible row, `compacted · 91k → 18k tok`, expanding to the summary. The full chat stays scrollable and in the session file.
- opencode's background summaries are left out: on a local server they compete with the running turn, and unused ones waste tokens.

### Retries
- Retried: connection failures, 408, 429, 5xx (including 530), and streams that break off. Not retried: other 4xx and quota or billing errors.
- Waits of 2, 4, 8, then 10 s with jitter, up to 10 times. `Retry-After` is honoured up to 15 minutes. With no network path at all, it keeps trying for up to an hour, at most 30 s apart. Timeouts retry at most 3 times.
- The chat shows `retrying in 4s (2/10): <reason>`; esc stops it. Partial text from a failed attempt is replaced. `--print` doesn't retry once text has been printed.

### Undo and redo
- **One undo step** starts at a typed message that started a turn. It includes steering messages, queued-up sub-agent reports and the automatic turns they start, up to the next step. A message sent after the turn ended starts its own step. An `@agent` launch is its own step.
- `/undo` takes back the last step, restores the files it changed, and puts the starting message back in the input. Repeating goes further back. `/redo` brings it all back. Only a newly typed message makes the undo final.
- A snapshot is taken before and after each model step that ran tools, **sub-agents included**, in the existing shadow git repo. A sub-agent's edits belong to the step that launched it, even when they land after that turn ended. Only files changed inside those intervals are restored, to their state before the step.
- `!` commands and the user's own edits are not taken back, unless they touched a file the agent changed in the same step. The current state is saved first, so redo brings everything back.
- `/undo` stops a running turn first. While sub-agents run it refuses, because their edits can't be told apart.
- Not undone, and said so in the row: git-ignored files, anything outside the project, and turns without a snapshot (old sessions, huge folders). For those, only messages are taken back.
- Snapshots are kept for 30 days.

### Usage statistics
**Why (owner):** see how many tokens were used with which model.

- **Usage statistics** in the ctrl+p menu, and `/stats`. Full screen; esc goes back.
- opencode's screen shows the year's total, an activity calendar, best streak, active days and sessions, but **no models** (those are only in its `opencode stats --models` command). springcode shows both on one screen:
  ```
  springcode / stats                          ‹ this year ›
                     4.8M  TOKENS
  M  · ■ ■ · ■ …   activity calendar
  12 days best streak · 41 active days · 96 sessions

  model                     requests   input  cached  output   total
  lmonster/qwen3.8-27b ████      812    3.1M       –    410k    3.5M
  openrouter/qwen3-coder ██      140    980k    610k    120k    1.1M
  lmonster/muse-glimmer          203    160k       –     40k    200k
  ```
- left/right changes the period: today, 7 days, 30 days, this year, all time. Models are sorted by total. `cached` is part of `input`; reasoning tokens are part of `output`, and each is counted once in `total`. A cost column appears when a listed model has `cost` in config, and is `–` for the others.
- Title and summary requests never enter the current context, so the context section shows them as one separate line, `other requests 2.1k`, for the session.
- **Every request the server was sent is recorded:** main chat, sub-agents, `--print`, compaction summaries, titles, retries and stopped turns. Undoing a turn or deleting a session doesn't remove its usage.
- Stored in an append-only log in the data directory, safe with several springcode processes: time, provider/model, project, session, kind, token counts, and whether they were estimated. No prompt text. It doesn't live in the session files, so reading it is quick and deletion doesn't lose it.
- Where the server reports no usage, the existing estimate is used and the number is marked `~`.
- Cached and reasoning counts are read from the response's usage details when the server sends them.
- springcode records no usage today, so **counting starts with this version**; older sessions can't be filled in. It is therefore built first in project 2.

### Session file
New line kinds for compaction, undo, redo and undo-made-final, next to the existing meta and message lines. Loading replays them. Existing sessions open unchanged.

## Project 3: input and sessions

**Goal:** composing a message and finding your way back to old work are as good as in opencode.

### Input
- **Mid-turn messages:** enter sends at the next model request. `ctrl+q` (or `/queue <text>`) holds it until the turn ends, then sends one at a time. Waiting messages show above the input:
  ```
  ┊ next step   use the v2 API instead
  ┊ after turn  then update the README
  ```
  `/queued` edits or removes them. If the turn is interrupted, waiting messages go back to the input rather than being sent.
- **`@file`:** `@` anywhere opens a file picker, honouring `.gitignore`, recent files first. At the very start agents are listed too, and an agent wins over a file of the same name. `@path#10-20` attaches those lines. Content is attached with the read tool's limits and `read` rules. Folders attach their listing.
- **Images:** ctrl+v with an image on the clipboard, a pasted image path, or `@image.png`. Shown as `[Image 1]`. Scaled down to opencode's `media.image` limits. If config says the model takes no images, it is refused with a note; otherwise it is sent. The `read` tool returns images too. Image tokens are estimated and counted. Images are stored beside the session.
- **Long pastes** collapse to `[Pasted ~120 lines]` and are sent in full.
- **`!command`** on an empty input runs a shell command of the user's own: no rules, output shown, and added to the history for the next message.
- **Prompt history:** up/down at the edges of the input; the last 50, kept across restarts in a file only the user can read. `!` commands are included.
- **`/editor`** opens the text in `$VISUAL` or `$EDITOR`.

### Sessions
- **Titles** are written by the model after the first turn (opencode's title prompt), using `agents.title.model` or `small_model`, else the current model. A model that isn't loaded on LM Studio is never loaded for this, and nothing is asked: the current model is used. The same holds for a `compaction` agent's model. `"titles": false` keeps today's first-message titles.
- `/rename`, `/fork` (from any of your messages), `/export` (Markdown or JSON, to a file or the clipboard), `/timeline` (jump to a message), `/find` (search the chat).
- The session list gets a filter, and ctrl+d deletes a session and its sub-agent sessions after a confirmation.

## Goals

1. Every opencode config case that failed in the 2026-11-30 check now loads and means the same, each with a test.
2. No `deny` rule is ever ignored.
3. A session can run past its context window, survive a dropped connection, and be undone and redone file-for-file.
4. The built-in tool definitions don't grow: none of the three projects adds a tool.
5. At the pause: a table of opencode features done, left, or left out on purpose, with startup time and first-request tokens before and after. The table is the section "Parity table" below; the measurements are in `docs/superpowers/STATUS.md` (Project 3 entry).

## Parity table (goal 5)

Written 2026-12-03 at the end of Project 3's implementation, from the code and its tests, not from this design. "done" means the feature exists and a test covers it; "done, untested" means it exists in code but has no test of its own (listed so the gap is visible). Project 3 is not yet reviewed, committed or merged.

### Project 1: config and permissions

| Feature | State |
|---|---|
| The nine failed opencode config cases load and mean the same | done (`cmd/spring/parity_test.go`) |
| Ordered rules, last match wins; `permission`, `permissions`, `tools` forms; key mapping | done (`TestLastMatchWins`, `TestPermissionsListBeatsSwitch`, `TestParityConfig`) |
| Shell command analysis with `mvdan.cc/sh` (chains, subshells, `sh -c`), unanalysable commands blocked under a `deny` | done (`internal/shellscan`) |
| Auto and manual mode (shift+tab, `/auto`, `/manual`, flags, setting) | done (`TestShiftTabToggles`, `TestTabTogglesMode`, `cmd/spring/approval_test.go`) |
| Saved "always" answers per project, `/permissions` | done (`TestSavedRoundTrip`, `TestSavedPerRoot`, `TestAlwaysShellPersists`) |
| Agent keys `permissions`, `system`, `disabled`; merged definitions; `agents.build`/`agents.plan` | done (`TestAgentRules`, `TestDisabledThenRedefined`, `TestPrintBuildAgent`) |
| `{file:path}`, parent-folder config, tolerant loading | done (`TestFileRef`, `TestParentConfig`) |
| `model` variant (`#high`) applied to requests | left (kept with a note; Project 6) |
| `default_agent`, system-wide and MDM-managed config | left out on purpose (Project 5 / non-goal) |
| Sandboxing, PowerShell, Windows | left out on purpose |

### Project 2: long sessions

| Feature | State |
|---|---|
| Instruction files (global, project, configured globs and URLs) with their own breakdown row | done (`TestInstructionsInSystem`, `TestInstructionsInMeterAtStartup`) |
| Automatic and manual compaction, overflow retry at 85/70/50/35%, collapsible compaction row | done (`TestAutoCompactsBeforeRequest`, `TestOverflowShrinks`, `TestLevels`, `TestCompactRow`) |
| Background compaction | left out on purpose (competes with a local server) |
| Retries with backoff and `Retry-After`, shown in chat | done (`internal/provider/retry_test.go`, `TestRetryRow`) |
| Snapshot per step, `/undo`, `/redo` | done (`internal/ui/undo_e2e_test.go`) |
| Usage statistics screen and append-only usage log | done (`TestStatsScreen`, `TestAppendConcurrent`, `TestRecordsServerCounts`) |
| Session-aware reclamation of recovery refs | left (Project 2 closeout) |
| Project 2 whole-branch sign-off | left (open; see `project-2-closeout.md`) |
| opencode `/usage` (hosted spend), `stats` CLI subcommand | left out on purpose (non-goal; Project 5) |

### Project 3: input and sessions

| Feature | State |
|---|---|
| Prompt history: last 50, kept across restarts, owner-only file, `!` commands included, edge navigation | done (`TestPromptHistoryRestart`) |
| Collapsed long pastes sent in full | done (`TestLongPastesCollapseAndAreSentInFull`, `TestQueuedMessageExpandsPastes`) |
| `/editor` via `$VISUAL`/`$EDITOR` | done (`TestEditorReplacesInputWithEditedText`, `TestEditorFallsBackToEDITORAndEmptyDraft`, `TestEditorFailureRestoresDraft`) |
| `!command` on empty input, output shown and added to the next message | done (`TestUserShellCommand`, `TestBangInsideTextIsNotAShellCommand`) |
| Mid-turn messages (next request) and `ctrl+q` / `/queue` (after turn); `/queued` edit and remove; return to input on interrupt | done (`TestAfterTurnMessagesAreSentOneAtATimeInOrder`, `TestQueuedEditAndRemove`, `TestInterruptPutsWaitingMessagesBackOnce`, `TestInterruptRestoreKeepsImageOnce`, `TestDeliverCancelledAfterResolveRequeues`) |
| `@file` mentions: spaces, line ranges, directories, read permissions and limits, also in queued and mid-turn messages | done (`TestSpacedFileMentionReadsRange`, `TestNextStepQueuedMentionResolved`, `TestAfterTurnQueuedMentionResolved`, `TestNextStepQueuedMentionDenied`) |
| `@` picker honouring `.gitignore`, recent first, agents first at the start | done (`TestAtPickerGitignoreFrecencyAgentsOnlyAtStart`, `TestFrecencyScoreAndRestart`, `TestFrecencyCorruptFileIgnoredAndCapped`, `TestSubmittedMentionsAreRecorded`, `TestAtPickerFilters`, `TestInvisibleAtPickerKeepsEsc`); "recent first" is opencode's frecency: each submitted `@file` mention and each file picked scores frequency / (1 + days since last use), kept by absolute path in an owner-only `frecency.json` next to the prompt history (newest 1000, a corrupt file is ignored); files never used keep the old order |
| Images: ctrl+v clipboard, pasted path, `@image.png`, `read` tool images, refusal for text-only models, stored beside the session, survive fork and deletion of the original | done (`TestCtrlVAttachesClipboardImage`, `TestCtrlVRefusedWhenModelTakesNoImages`, `TestMentionImageSubmissionRegression`, `TestForkImageSurvivesOriginalDeletion`, `TestLargeClipboardImageIsScaledAndSurvivesReopen`, `TestNormalizeImageScalesDown`, `TestNormalizeImageShrinksBytes`, `TestMeasureCountsImages`, `TestEstimateCountsImages`, `TestImageStoredBesideSessionLoadsAfterReopen`) |
| Model-written titles (title agent, `small_model`, else current model; unloaded LM Studio model never started; `"titles": false`) | done (`TestModelTitle`, `TestTitleModelChain`, `TestTitleModelUnreachable`, `TestTitlesOff`); not run for `--print` (decision) |
| `/rename`, `/fork`, `/export` (file and clipboard), `/timeline`, `/find` | done (`internal/ui/session_e2e_test.go`); `/fork` holds history before the chosen message and puts its text in the input, as opencode |
| Session list filter, ctrl+d delete of a session and children with confirmation, images removed with it | done (`TestSessionListFilter`, `TestDeleteSessionWithConfirmation`, `TestDeleteTreeRemovesImages`) |
| Expandable "Thinking" row, click to open and close collapsible rows | done (`TestThinkRowExpand`, `TestLiveThinkingToggle`, `TestClickLiveThinkingToggle`) |
| Images of the forked-from message restored into the input | left (plain text only) |
| Configurable keybinds, new CLI subcommands | left out on purpose (Projects 5 and 7) |
| Session tabs, stash, `/btw`, moving sessions, MCP prompts and resources | left out on purpose (non-goal) |
| Select text in chat with auto-copy, model-picker search, tool-output rows, Markdown tidy | left (Project 4 backlog, `plans/project-4-backlog.md`) |

## Non-goals

- `default_agent` (project 5). System-wide and MDM-managed config.
- Anything from projects 4–7, including configurable keybinds and new CLI subcommands.
- opencode's `/usage` (OpenCode Console limits and spend, tied to its hosted service), and the `stats` CLI subcommand (project 5).
- Session tabs, stash, side questions (`/btw`), moving sessions, MCP prompts and resources.
- Sandboxing. PowerShell and Windows.

## Anti-goals

- A rule that looks active but isn't.
- Tokens sent to the model that the breakdown doesn't show (instructions, summaries, images and titles included).
- `/undo` losing work that `/redo` can't bring back.
- Noticeably slower startup. Network access stays out of the path to the first frame.

## Constraints

- Go, the existing Charm stack, macOS first, Linux should work. One planned new dependency for project 1: `mvdan.cc/sh/v3`. `golang.org/x/image` is allowed for scaling.
- Prompt text adapted from opencode (MIT) goes in `prompts/` with credit in `CREDITS.md`. No code from Crush.
- Each project ends with tests passing (`go test ./...`, `go vet ./...`), updated README, `/help` and `STATUS.md`, and is usable by itself. Tests use the mock server, never the owner's models.
- The README's "asking before it changes anything" is replaced with what auto and manual mode do.

## Calls made during design (owner may correct)

- A rule the user wrote as `ask`, and `.env` reads, still ask in auto mode.
- A malformed permission rule stops startup (opencode only warns).
- Shell "always" answers persist; others last the session.
- PLAN mode keeps asking for shell (opencode allows it there).
- No background compaction, and the 40% buffer limit.
- `/undo` refuses while sub-agents run.
- Generated titles are on by default, at the cost of one small request per session.
- Usage statistics is in project 2, and per-model rows and periods are added to opencode's screen.
- `/config` switches sit below patterned rules; unloaded models are never loaded for titles or summaries; what "the project" means.
- Keys: shift+tab for auto/manual, ctrl+q to queue.

## Left to the builder

Package layout; marker line format; parser wrapper structure; dialog layout within the existing style; how clipboard images are read on each system; fuzzy matching; test structure; commit boundaries.
