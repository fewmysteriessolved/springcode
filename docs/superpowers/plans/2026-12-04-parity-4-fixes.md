# Project 4 fix round (final-review follow-up)

Spec: `docs/superpowers/specs/2026-12-03-opencode-parity-4-tools-design.md`. Source: the final whole-branch review of Project 4 (`0740040..2bd1c49`), report at `.superpowers/sdd/2026-12-03-parity-4-tools/final-review-report.md`.

## Global Constraints

- Go; keep `go vet ./...`, `gofmt -l .`, `go test -count=1 ./...` and `go test -race` on touched packages green.
- No behaviour change outside the items below. Nothing is committed or pushed; the owner commits.
- Escaping uses the existing single `HarnessTags` list and its escape helper (the one instruction files and `StallNote` use). Do not add a second tag list.

## Task 1: Fix round

- [ ] **1. Job exit state with a lingering child.** In `internal/tool/jobs.go` `finish`, a `cmd.Wait` error that `errors.Is(err, exec.ErrWaitDelay)` (a child kept stdout open past `cmd.WaitDelay`) must report the real exit code from `cmd.ProcessState` (`"exited 0"` for `sleep 30 & echo hi; exit 0`), not `"exited -1"`. Signals and real failures keep their current states. Extend `TestOrphansDieWithTheJob` (or add a test) to assert the state, and that a non-zero exit with a lingering child reports that code.
- [ ] **2. Escape job and sub-agent output injected as user-role text.** `compact.BackgroundShell` (`internal/compact/select.go`) puts the job log tail inside `<background-result shell=...>`; escape harness tags in that tail with the shared helper so `</background-result>`, `<stall-check>` etc. in program output cannot close or forge framing. Apply the same to the sub-agent report text in `BackgroundResult`. Ordinary text, including `<div>`, passes through unchanged. Tests: forged closing tag and `<stall-check>` in job output render escaped; plain output byte-identical.
- [ ] **3. Bump `golang.org/x/net`** to the latest release compatible with the module's Go version (at least v0.38.0); `go mod tidy`; tests green.
- [ ] **4. `webfetch` is read-only for snapshots.** Add `webfetch` and `question` to `readOnlyTools` in `internal/agent/snap.go`; add or extend a test that a step with only those calls takes no pre-step snapshot.
- [ ] **5. README notes.** Add, in the relevant sections, short lines saying: a project-level `lsp.<name>.command` starts that program on the first edit of a matching file without a prompt (as project MCP servers do); a background job's end is told to the model at its next request (reword "the model is told when it exits"); `kill -9` of springcode leaves background jobs running, and jobs keep running across `/new`; the first edit of a `.go` file can wait up to about 13 s while gopls starts.
- [ ] **6. STATUS.md.** Update the "Resume here" section of `docs/superpowers/STATUS.md`: Project 4 is merged (PR #3, `2bd1c49`; PR #4 picker fallback `456c92f`), the final review ran on 2026-12-04 ("with fixes", 2 Important), and this fix round on branch `project-4-fixes` addresses them. Keep the owner's open items; drop the "uncommitted on branch project-4" wording.
