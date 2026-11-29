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
