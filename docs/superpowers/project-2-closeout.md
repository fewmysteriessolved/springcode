# Project 2 regression closeout

## Scope and status

Reviewed the eight requested blocker areas against the working tree. No commit,
push, merge, or Project 3 work was performed. The earlier full normal and full
race suites passed. A new scoped fix and regression tests were added during this
closeout; the affected-package race run passed in all five packages with no
reported races. This is a
targeted regression review, not the still-required independent whole-branch
review recorded in STATUS.md.

## Evidence

| Area | Implementation | Meaningful coverage |
|---|---|---|
| Recovery retention | `internal/snapshot/snapshot.go`: pins the tree before returning the recovery snapshot, including the identical-tree path. Recovery refs are excluded from age-based ref deletion. | `TestRecoverySurvivesCrossProcessPrune` in `internal/snapshot/restore_test.go`: another process advances cleanup beyond retention, a fresh tracker restores exact mixed-ending and binary bytes. `TestPrune` checks ordinary snapshot expiry. |
| Unfinished restoration | `internal/session/view.go`: Commit and BeginStep reject unfinished recovery after refreshing under the transaction lock. UI retries an incomplete redo from its saved operation. | `TestReviewCommitPreservesPendingOperation`: live, stale, and reopened handles; unchanged journal and recovery data. `TestPendingRedoAndCommit`: redo recovery survives rejected commit. Existing UI restoration tests cover retry. |
| Session locking/replay | `internal/session/session.go`: stable sidecar lock, bounded contention wait, incremental replay, full reload after rename or truncation, locked Metadata accessor. | `TestProcessTransactions`, `TestReviewMutationContentionReturns`, `TestReviewSuffixRepairAndTitleRename`, `TestTitleWriteFailures`, and the session event-log property test. |
| Overflow retries | `internal/agent/agent.go`: print mode keeps partial output without retry; replacement emits RetryEvent; terminal errors preserve partial text. | Existing `TestOverflowShrinks`, `TestOverflowGivesUp`, `TestOverflowSummaryFailsOtherwise`, `TestOverflowNoProgressGoesToNextStep`; new `TestCloseoutOverflowPartial` verifies replacement and print paths. |
| Checkpoint identity | `internal/provider/provider.go`, `internal/session/view.go`, `internal/compact/select.go`: generated metadata identifies checkpoints rather than user-text prefixes. | `TestUserCheckpointSpoofIsNotCheckpoint`, `TestLevelsCheckpoint`, and session replay/property coverage. |
| Subagent shutdown | `internal/agent/runner.go`: admission mutex serializes launch side effects with Close. Failed admission removes the child journal. | New `TestCloseoutShutdownDuringFailedAdmission` pauses after child creation, starts shutdown, then fails admission; verifies shutdown waits and no child journal or parent step remains. Existing runner shutdown tests also apply. |
| Snapshot-record errors | `internal/agent/snap.go` returns AddSnap errors; `runTools` propagates the error. | New `TestCloseoutSnapshotRecordFailure` succeeds at taking a snapshot, removes the journal before recording, and requires the wrapped recovery-record error. |
| Switching during restoration | `internal/ui/commands.go`, `dialogs.go`, and the restoration handler prevent switching and ignore stale completion messages. | `TestReviewRestorationPreventsSwitch` exercises new session, picker, resume, and stale completion. |

## Additional gap fixed

`restoreAndFinish` previously treated a missing tracker as successful restoration
even when file recovery was required. It now reports each file as failed and
keeps the operation unfinished. `TestCloseoutMissingTrackerKeepsRecovery`
reproduces that case and verifies no successful-file report or finish marker.

## Whole-branch follow-up (2a641ae through the working tree)

Project 2 remains open. Open, Append, and SetTitle now allow five seconds for cross-process transactions; interactive resume uses TryOpen to report contention immediately. Both session contention tests passed three consecutive times under the race detector. The post-change full uncached race suite passed, and `go vet ./...` reported no diagnostics.

Neither of the two full uncached normal runs passed: the first exceeded the time limit in `TestPropertyLevels`; the second passed compact but timed out in `TestUndoRedoEndToEnd` while waiting for the initial agent turn, before undo began. An earlier background race run also reported that UI timeout and the transaction failure. The cause of the UI timeout is unconfirmed. `git diff --check 2a641ae` still reports trailing spaces in all three stats golden files. Independent whole-branch review remains outstanding; the reviewer must use the model currently selected by the owner at the time of review.

## Earlier targeted checks

- Latest full `go test ./...`: passed across all packages (some cached), confirmed by the completed background run.
- New closeout tests in agent and UI: passed.
- Vet for agent, session, snapshot, compact, and UI: passed.
- `git diff --check`: passed.
- `go test -race -count=1 -p 1 ./internal/agent ./internal/session ./internal/snapshot ./internal/compact ./internal/ui`: passed in all five packages, including UI; no reported races.

## Recovery decisions for Project 2

- P20 is superseded for unfinished restoration: `Commit` and `BeginStep` must return an error without appending a journal entry or discarding the saved recovery data. This applies after reopening the session and through a stale handle. The user can retry restoration; once it finishes, normal commit behavior resumes. This aligns the session API with P28 and P29.
- Keep recovery refs pinned after restoration completes. Project 2 accepts the disk growth: elapsed time alone does not establish that no session still needs a tree. Session-aware reclamation is deferred. Ordinary snapshot expiry remains in scope.

## Remaining closeout requirements

- Whole-branch sign-off remains open. The owner requires the model active in the main chat to review the local checkout directly, without a subagent, substitute model, or sandbox. This supersedes the earlier separate-reviewer requirement.
- Verify the recovery decisions above in the whole-branch review.
