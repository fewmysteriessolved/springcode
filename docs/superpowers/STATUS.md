# springcode: where we are

Read this first when resuming in a new session.

- **Design (approved):** `docs/superpowers/specs/2026-11-29-springcode-design.md`
- **Phase 1 plan:** `docs/superpowers/plans/2026-11-29-springcode-phase1-core.md`. Tasks are ticked `- [x]` as they finish.
- **Execution method (chosen by the owner):** subagent-driven, using `superpowers:subagent-driven-development`. A fresh implementer works on each task, and a reviewer checks it before the next task starts.
- **Reference:** read-only opencode clone at `~/Documents/visual_code/opencode-ref`.

## Resume here (2026-12-02)

Completion work is on `feat/complete-pending-plans`, branched from `55d6949`. The [repository audit](../current-code-audit.md) records findings against the earlier baseline. A fresh `go vet ./...` passed; the full race suite reproduced two failing parser guard tests in `internal/agents`. Project 2 final review and Project 3 implementation are active. The owner waived the Opus requirement and authorized completing both projects.

- **Project 1** (config and permissions): complete, final review and its fixes done (`54fbc1d`).
- **Project 2** (long sessions): all 10 tasks complete and reviewed (`40726a2`). **Open:** the final whole-branch review was stopped partway, so start it again from scratch, then do one fix wave and one check. After that: write the plan for project 3 (input and sessions, spec § Project 3), get the owner's approval, build it the same way, then pause and report how far springcode has come.
- **Owner's choices for the remaining work:** subagent-driven; Sonnet builds and does follow-up checks, Opus does main and final reviews (undo-related reviews on Opus too); continue without stopping for routine choices; "pause" in the main chat stops everything; nothing is merged or pushed without asking.
- **Ledgers** (rulings, deferred minors, review history) are local and not in git: `.superpowers/sdd/<plan name>/progress.md`. Read the one for the plan you're continuing first. The final review of project 2 must triage its `minor (deferred)` lines.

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
