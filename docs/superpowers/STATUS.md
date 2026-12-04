# springcode: where we are

Read this first when resuming in a new session.

- **Design (approved):** `docs/superpowers/specs/2026-11-29-springcode-design.md`
- **Phase 1 plan:** `docs/superpowers/plans/2026-11-29-springcode-phase1-core.md`. Tasks are ticked `- [x]` as they finish.
- **Execution method (chosen by the owner):** subagent-driven, using `superpowers:subagent-driven-development`. A fresh implementer works on each task, and a reviewer checks it before the next task starts.
- **Reference:** read-only opencode clone at `~/Documents/visual_code/opencode-ref`.

## Resume here: Project 4 merged, fix round open (2026-12-04)

**Project 3 is merged to `main`** (PR #2, `0740040`), along with Projects 1 and 2 (PR #1). **Project 4 (tools and chat polish) is merged** (PR #3, `2bd1c49`; PR #4, the picker walk fallback, `456c92f`). All 14 tasks of the plan were done and each passed its own review. The final whole-branch review ran on 2026-12-04 ("with fixes", 2 Important); this fix round on branch `project-4-fixes` addresses them (plan `plans/2026-12-04-parity-4-fixes.md`). Nothing is committed, pushed or merged without the owner's go-ahead.

- **Spec:** `specs/2026-12-03-opencode-parity-4-tools-design.md` (decisions, per-feature behaviour, parity table at "Parity table (goal 5)").
- **Plan:** `plans/2026-12-03-parity-4-tools.md`. Backlog: `plans/project-4-backlog.md`.
- **Built:** text selection with copy on release; typing filters in pickers; chat tidy (inline code, leaked tool-call text, unclosed backticks, turn order); expandable tool output (`tui.tool_output`, `tui.tool_output_lines`); `${TOOL:}` / `${IF:}` placeholders in prompts; escaped harness tags in instruction files; tools `todowrite` (off by default), `question` (interactive runs), `webfetch`, `apply_patch` (chosen by model, `gpt-5` and later), background `shell` with `/shells`; opt-in `stall_check`; minimal LSP diagnostics after edits (`lsp`, gopls by default).
- **Not in Project 4:** `websearch` (hosted providers), MCP resources (Project 6), session search, image/video generation, artifacts, automation, Code Mode.
- **Open for the owner:**
  - Request size: the default tool set grew by 1,056 B (~264 tokens, +21.6%) in `--print`, and by about 2.3 KB (~585 tokens, +48%) in the interactive UI, which also offers `question`. See the measurements table below. `"tools": {"question": false}` and `"tools": {"webfetch": false}` take them out.
  - Defaults chosen from opencode that the owner may flip: `todowrite` off; `question` on in interactive runs; `apply_patch` instead of `edit` and `write` for `gpt-5` and later models (`"tools": {"apply_patch": false}` undoes it); `stall_check` off; gopls is the only default language server. (Selection copying on release, with no confirmation, was confirmed by the owner on 2026-12-03.)
  - Explicit `sidebar.sections` lists must add `"todo"` to show the todo list.
  - Deny rules never hide tools from the model (any tool); a candidate for Project 7.
  - Redirect hops after an approved first `webfetch` hop are checked against `deny` rules only (an `ask` rule does not stop at a hop).
  - Left for later (small): a note starting with a glyph and a space loses it on copy; lazy leak regex can swallow a real `</tool_call>` after a skipped in-code opener; a UI-queued message is not seen by the stall guard; a language server that stalls writes for 2 s during indexing with a frame over 64 KB loses diagnostics for the session; a job's end notice for a session locked by another process stays in memory only.
  - Project 2's sign-off (`project-2-closeout.md`); whether raw `reasoning_content` from local models should show as Thinking rows; the forked-from message's images are not restored to the input.
- **Ledgers** (rulings, deferred minors) are local and git-ignored: `.superpowers/sdd/<plan name>/progress.md`.
- **Verification, 2026-12-03:** `go vet ./...`, `go test -count=1 ./...` and `go test -race -count=1 ./...` passed on 2026-12-03 (details in the Project 4 section below).

### Project 3 state (kept for reference, 2026-12-03)

Project 3 (input and sessions) completed all tasks of `plans/2026-12-02-parity-3-remaining.md` and `plans/2026-12-02-parity-3-input-sessions.md`; its final review's fix wave was re-reviewed clean, and on 2026-12-03 `go vet ./...`, `go test -count=1 ./...` and `go test -race -count=1 ./...` passed on the final tree. Merged as PR #2 (`a24edb7`, merge `0740040`). Parity table: `specs/2026-11-30-opencode-parity-1-3-design.md`, "Parity table (goal 5)".

- **Project 1** (config and permissions): complete.
- **Project 2** (long sessions): merged, **not signed off**; the independent whole-branch review is still open (`project-2-closeout.md`).
- **Owner's choices:** subagent-driven; Sonnet builds and reviews; continue without stopping for routine choices; nothing is merged or pushed without asking.

## How to resume a plan

1. Run `git log --oneline` to see which task commits exist.
2. Read the plan's ledger (above); trust it and git over memory.
3. Continue with `superpowers:subagent-driven-development` from the next open step.

## Progress

| Task | State |
|---|---|
| 1 Config | done (f8b41eb) |
| 2 Provider | done (843a16c) |
| 3 Tokens | done (92f8ba2) |
| 4 Tools + permissions | done (03c81ef) |
| 5 Snapshot | done (58fbed2) |
| 6 Sessions | done (60e79eb) |
| 7 Agent loop | done (8ec3045) |
| 8 UI shell | done (f215734) |
| 9 Sidebar + status bar | done (c6edf8d) |
| 10 Dialogs | done (686d74b) |
| 11 Binary + E2E + README | done (4bffcc7) |

**Phase 1:** merged to main and pushed to github.com/fewmysteriessolved/springcode (private). Next: owner runs against lmonster to fill the README Baseline; then brainstorm/plan phase 2 (agents).
- Logo, session section, warm palette: done (bff2e9e)
- springcode.jsonc + configSource: done (2b7db0c)
- MCP servers, /mcp, /config, logo toggle, sidebar dividers: merged to main (2430f02)
- Chat tidy (collapsible thinking, grouped tool rows, row cursor): merged to main (c499cbf), on top of qwen's /statusline, mouse scrolling and esc-interrupt
- Agents, sub-agents, skills, LM Studio model loading: merged to main (78b6a52)
- Release flow (release.yml, install.sh, --version): v0.1.0 released 2026-11-29 — https://github.com/fewmysteriessolved/springcode/releases/tag/v0.1.0
- Opencode parity project 1 (rules, shell checks, auto/manual mode, saved "always" answers, tolerant config loading, merged agents): done on branch `feat/opencode-parity`, not merged. Spec: `docs/superpowers/specs/2026-11-30-opencode-parity-1-3-design.md`. `cmd/spring/parity_test.go` runs the nine failed cases through the binary.
  - Next: project 2 (long sessions: instructions, compaction), then project 3, then a pause.
  - Measured against `main` (702f6b0), same machine, mock server, empty HOME, 20 runs each (median, range):

    | | main | branch |
    |---|---|---|
    | `--version` | 28.6 ms (28.1-29.5) | 28.6 ms (28.0-29.7) |
    | `--print` start to first request | 40.1 ms (37.7-44.3) | 41.7 ms (40.4-42.7) |
    | first request: system message (bytes of its JSON / 4) | 218 tokens (874 B) | 218 tokens |
    | first request: tool definitions (bytes of their JSON / 4) | 1224 tokens (4898 B) | 1224 tokens, byte-identical |
    | binary | 25.9 MB | 26.7 MB (+3.0%) |

    Startup to first frame needs a terminal, so it was not measured; the two rows above are what was. The whole first request body is byte-identical between the two.
- Opencode parity project 2 (instructions, usage statistics, retries, compaction, snapshots per step, /undo and /redo): tasks done, final review open, on branch `feat/opencode-parity`, not merged. Spec: `docs/superpowers/specs/2026-11-30-opencode-parity-1-3-design.md`. `cmd/spring/long_test.go` runs a long session through the binary (window 16384); `internal/ui/undo_e2e_test.go` runs /undo and /redo with a real agent and tracker.
  - Next: project 3 (input and sessions), then a pause.
  - Measured against 54fbc1d (project 1's end), same machine, mock server, empty HOME, 20 runs each, base and branch alternating (median, range). The machine was busy (load average about 12), so the absolute times are higher than in the project 1 table; read the difference, not the level. A second pass of the first two rows gave base 92.9 / 108.6 ms and branch 98.3 / 120.1 ms.

    | | 54fbc1d | branch |
    |---|---|---|
    | `--version` | 105.0 ms (68.9-631.5) | 100.7 ms (80.1-577.9) |
    | `--print` start to first request | 115.0 ms (93.0-168.0) | 132.3 ms (94.3-154.5) |
    | first request body, no instruction files | 5914 B | 5914 B, byte-identical in all 20 runs |
    | system message / tool definitions (bytes / 4) | 211 / 1229 tokens | 211 / 1229 tokens |
    | tracker start in a repo of 5,000 files (once per session) | 7071 ms (6685-7504) | 7011 ms (6560-7986) |
    | modified-files check (`Stats`) after one edit | 85 ms (63-117) | 75 ms (62-99) |
    | one step's two snapshots (before and after), one edit each | none | 279 ms (244-339) |
    | binary | 26,771,410 B | 27,469,778 B (+2.6%) |

    `--print` reaches its first request about 12-17 ms later than at 54fbc1d under the same load; the cause isn't known yet.

    54fbc1d took no snapshots per step, so the step row has no base value. Startup to first frame needs a terminal, so it was not measured. The tracker start runs off the UI loop, and messages wait for it, in both versions.
- Opencode parity project 3 (input and sessions): implementation complete, final review open, uncommitted on branch `project-3`. Spec: `docs/superpowers/specs/2026-11-30-opencode-parity-1-3-design.md` (parity table at "Parity table (goal 5)").
  - Measured 2026-12-03 against `6bd1f57` (`main`, Project 2's end), both built with `go build -trimpath -ldflags "-s -w"`, same machine (load average about 2), local mock OpenAI-compatible server, temp HOME and data directories, empty working directory, 20 runs each, alternating (median, range):

    | | 6bd1f57 | project-3 |
    |---|---|---|
    | `--version` | 25.3 ms (24.2-351.2) | 25.5 ms (24.4-27.1) |
    | `--print` start to first request | 41.5 ms (39.3-47.3) | 41.8 ms (39.6-42.9) |
    | first request body | 5853 B | 5853 B; bodies identical within each build (20 runs per build, 40 in all) and between the two builds' first bodies |
    | system message / tool definitions, estimated tokens (bytes / 4, not server counts) | ~203 / ~1224 tokens (811 / 4898 B) | same, byte-identical |
    | binary | 19,974,498 B | 20,398,114 B (+2.1%) |

    The one 351 ms `--version` run is a cold first launch. Startup to first frame needs a terminal and was not measured; the earlier same-day numbers in the Project 3 handoff note (since deleted; first frame +11.6 ms, first request +38.7 ms): the +38.7 ms first-request difference did not reproduce in this table, which supersedes it for `--print`. All token figures here are estimates (bytes / 4), and the measurement is `--print` only: no TUI, no title request and no usage tracker ran. The tracker rows of the Project 2 table were not repeated; Project 3 changes nothing in the tracker. `--print` gets no model-written title, so a title request never precedes the first request.
  - Verification on the final worktree, 2026-12-03: `go vet ./...` clean; `go test -race -count=1 ./...` passed in every package (78 s wall; `cmd/spring` 51 s, `internal/ui` 59 s, `internal/config` 41 s).
- Opencode parity project 4 (tools and chat polish): implementation complete, uncommitted on branch `project-4`. Spec: `docs/superpowers/specs/2026-12-03-opencode-parity-4-tools-design.md` (parity table at "Parity table (goal 5)").
  - Measured 2026-12-03 against `0740040` (`main`, Project 3's merge), both built with `go build -trimpath -ldflags "-s -w"`, same machine, local mock OpenAI-compatible server, temp HOME and data directories, empty working directory, `--print "hello"`, 20 runs each, alternating base and branch (median, range). The system message is byte-identical (813 B, ~203 tokens) in all three configurations. Tokens are estimates (bytes / 4); bytes are the compact JSON of the `tools` array in the first request body.

    | Tool definitions in the first request | 0740040 | project-4 | difference |
    |---|---|---|---|
    | default set, non-patch model (`mock/m`) | 4,898 B, ~1,225 tok (7 tools) | 5,954 B, ~1,489 tok (8 tools: + `webfetch`) | +1,056 B, +264 tok (+21.6%) |
    | patch model (`mock/gpt-5`) | 4,898 B, ~1,225 tok | 5,800 B, ~1,450 tok (`edit` and `write` out, `apply_patch` in, `webfetch` in) | +902 B, +226 tok (+18.4%) |
    | every tool on (`tools: {todowrite: true}`), non-patch model | 4,898 B, ~1,225 tok | 7,033 B, ~1,758 tok (9 tools: + `todowrite`, `webfetch`) | +2,135 B, +534 tok (+43.6%) |
    | first request body, default set | 5,855 B | 6,916 B | +1,061 B |

    Per tool (compact JSON of the definition): `shell` 746 B before, 1,144 B now (+398: the `background` property and its text); `webfetch` 657 B; `todowrite` 1,078 B; `apply_patch` 1,382 B (replaces `edit` 1,028 B and `write` 507 B, together 1,535 B); `read` 767, `edit` 1,028, `write` 507, `glob` 537, `grep` 985, `list` 320 B are byte-identical to `0740040` (the `${TOOL:}` and `${IF:}` placeholders render to the same text). The default set grew by `shell` (+398) and `webfetch` (+657), 1,055 B plus a comma.

    `question` is offered only in interactive runs, so `--print` does not include it. Its share was computed with a temporary Go test in `cmd/spring` (since removed) that built the same registry the program builds (`parentTools`) and called `Agent.ToolDefs()` with `Interactive` false and true: the interactive set is 1,281 B (~320 tokens) larger, `question` being the only difference. So the interactive default is about 7,235 B, ~1,809 tokens (+2,337 B, ~+584 tokens, +48% against `0740040`); that figure uses Go's own JSON escaping for the one tool and is approximate to a few tens of bytes.

    | | 0740040 | project-4 |
    |---|---|---|
    | `--version` | 30.3 ms (29.6-35.4) | 30.0 ms (29.4-31.7) |
    | `--print` start to first request, default | 48.0 ms (46.1-446.7) | 47.9 ms (45.9-398.0) |
    | `--print` start to first request, `gpt-5` | 47.2 ms (45.1-49.7) | 47.7 ms (45.1-53.9) |
    | `--print` start to first request, todowrite on | 46.9 ms (45.0-48.4) | 46.9 ms (44.1-48.1) |
    | binary | 20,431,730 B | 20,969,490 B (+2.6%) |

    The first run of each configuration (cold) gave the 446 and 398 ms maxima. Startup to first frame needs a terminal and was not measured. The LSP manager starts nothing until a file with a known extension is edited, so it adds nothing to startup. Measured with `--print` only: no TUI, title request or usage tracker ran.
  - Verification on the final worktree, 2026-12-03: `go vet ./...` clean (no output); `go test -count=1 ./...` passed in every package; `go test -race -count=1 ./...` passed in every package (`cmd/spring` 55 s, `internal/ui` 75 s, `internal/config` 40 s, `internal/lsp` 31 s). `gofmt -l .` clean.
  - Real binary in a pseudo-terminal (mock provider, temp HOME), 2026-12-03: dragging across a reply wrote an OSC 52 sequence whose text was exactly the selected words; typing `oth` in the model picker (`ctrl+o`) left `mock/other-model`, `esc` cleared the filter and the next `esc` closed it; one scripted call each of `todowrite` (rows and `[•]`/`[ ]` markers), `question` (dialog, Enter chose "Red", the answer reached the model), `webfetch` (page as markdown), `apply_patch` (diff row, file changed on disk, Modified files `1 files +1 -1`) and a background `sleep 60` (row "running", `/shells` lists it, Enter then `y` stops it, no process left). The check found that SIGHUP left the background `sleep` running; fixed (SIGHUP and SIGTERM now stop jobs and language servers, `TestPrintSignalStopsBackgroundJob`, re-checked in the pty).
