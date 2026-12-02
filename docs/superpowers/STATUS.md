# springcode: where we are

Read this first when resuming in a new session.

- **Design (approved):** `docs/superpowers/specs/2026-11-29-springcode-design.md`
- **Phase 1 plan:** `docs/superpowers/plans/2026-11-29-springcode-phase1-core.md`. Tasks are ticked `- [x]` as they finish.
- **Execution method (chosen by the owner):** subagent-driven, using `superpowers:subagent-driven-development`. A fresh implementer works on each task, and a reviewer checks it before the next task starts.
- **Reference:** read-only opencode clone at `~/Documents/visual_code/opencode-ref`.

## Resume here — Project 2 handoff (2026-12-02)

Branch **`feat/complete-pending-plans`** (pushed to GitHub). It contains all of `feat/opencode-parity` plus `55d6949` (`docs/current-code-audit.md`, the owner's audit notes) and `2b2ae1c` (work in progress from outside the parity run: session transactions, usage, restore, agents front matter, a project 3 checklist; vet and full suite passed, not yet reviewed). Nothing is merged into `main`.

- **Project 1** (config and permissions): complete (`54fbc1d`).
- **Project 2** (long sessions): all 10 implementation tasks were completed and reviewed; regression fixes are committed as **`ac10b5e` — `Fix Project 2 recovery and concurrency regressions`**, pushed to the branch above. **Project 2 is not signed off.** The targeted closeout is in `docs/superpowers/project-2-closeout.md`; it does not replace the independent whole-branch review.
- **Project 3 has not started.** Finish Project 2 closeout first. Then write the full Project 3 plan from the spec and `docs/superpowers/plans/2026-12-02-parity-3-input-sessions.md`, obtain the owner's approval, implement it, and pause to report, as previously agreed.
- **Owner's choices:** subagent-driven; Sonnet builds and does follow-up checks, main and final reviewers use the model currently selected by the owner at the time of review (undo-related too); continue without stopping for routine choices; "pause" in the main chat stops everything; nothing is merged or pushed without asking.
- **Ledgers** (rulings, deferred minors, review history) are local and git-ignored: `.superpowers/sdd/<plan name>/progress.md`. Read the project 2 one first.

### Verified repository state at handoff

- `HEAD` is `ac10b5e`; `git status --short --branch` shows the feature branch tracking its origin with no ahead/behind indication.
- Before this handoff edit, there were no tracked working-tree changes. The only untracked files were `.DS_Store` and `cmd/.DS_Store`; leave them alone.
- Nothing has been merged into `main`. No PR existed at the last check; PR status was not rechecked during this handoff.
- This handoff updates documentation locally; it has not been committed or pushed. Ask before further commits or pushes, per the owner's standing instruction.

### What the next session must do

1. Read this file, `project-2-closeout.md`, the Project 2 local ledger, and `docs/current-code-audit.md`. Check current git state before changing anything.
2. The model the owner is using in the main chat performs the **whole-branch review from `2a641ae` through the current working tree** directly in the local checkout. This owner instruction supersedes earlier references to a separate independent reviewer: do not delegate the review, substitute another model, or use a sandbox. Review `2b2ae1c` as fully as task work (P31), the regression commit, uncommitted changes, deferred minors, and audit notes. If the active model cannot access the checkout, report the blocker. Sign-off requires the completed whole-branch review; targeted checks alone do not count.
3. **Verify revised P20 in the final review:** the local ledger and `project-2-closeout.md` now record that `Commit` and `BeginStep` reject unfinished restoration without changing the journal or discarding recovery data. Normal commit behavior resumes after restoration finishes. The whole-branch reviewer must verify this recorded decision against implementation and regression coverage; targeted tests alone are not independent sign-off.
4. **Verify the recorded recovery-ref decision:** `project-2-closeout.md` records retaining recovery refs after restoration completes and accepting disk growth for Project 2. Session-aware reclamation is deferred. Verify this decision in the whole-branch review; do not claim garbage collection is complete.
5. Apply the resulting scoped Project 2 fix wave, run checks appropriate to changes, update closeout evidence and this status, and report to the owner. Keep Project 3 on hold and do not merge into `main`.

### Validation already received

- Reported passing after the implementation work: `go test ./...`, `go vet ./...`, `git diff --check`, full race tests, and focused race tests. The closeout notes some cached normal-suite results.
- The closeout records a passing uncached focused race command: `go test -race -count=1 -p 1 ./internal/agent ./internal/session ./internal/snapshot ./internal/compact ./internal/ui`.
- No tests were rerun for this documentation-only handoff. These are prior results, not a new independent review.
- The closeout's opening statement that no commit/push was performed describes its earlier targeted review; the later commit/push of `ac10b5e` supersedes that repository-state description.

### Reminder state

The prior conversation reported the Project 2 progress reminder as active because Project 2 remains open. Its actual automation state was not verified during this handoff.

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
