# springcode: where we are

Read this first when resuming in a new session.

- **Design (approved):** `docs/superpowers/specs/2026-11-29-springcode-design.md`
- **Phase 1 plan:** `docs/superpowers/plans/2026-11-29-springcode-phase1-core.md`. Tasks are ticked `- [x]` as they finish.
- **Execution method (chosen by the owner):** subagent-driven, using `superpowers:subagent-driven-development`. A fresh implementer works on each task, and a reviewer checks it before the next task starts.
- **Reference:** read-only opencode clone at `~/Documents/visual_code/opencode-ref`.

## How to resume

1. Run `git log --oneline` to see which task commits exist.
2. Open the plan. The first task without all its boxes ticked is the next one.
3. Continue with `superpowers:subagent-driven-development` from that task.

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
