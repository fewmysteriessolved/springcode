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

## Checks

- Latest full `go test ./...`: passed across all packages (some cached), confirmed by the completed background run.
- New closeout tests in agent and UI: passed.
- Vet for agent, session, snapshot, compact, and UI: passed.
- `git diff --check`: passed.
- `go test -race -count=1 -p 1 ./internal/agent ./internal/session ./internal/snapshot ./internal/compact ./internal/ui`: passed in all five packages, including UI; no reported races.

## Remaining closeout requirements

- Independent whole-branch review/sign-off required by STATUS.md has not been
  supplied by this targeted review. Project 2 is not declared complete.
- Resolve the contract conflict with ledger ruling P20: it says Commit clears
  unfinished operations, whereas the current guard rejects them. Current tests
  verify the stricter behavior, but passing tests do not approve that change to
  the recorded contract. The final reviewer must explicitly resolve this.

Recovery refs currently retain saved trees conservatively after completion;
session-aware reclamation is not implemented. This trades disk retention for
recoverability and is not a claim of completed lifecycle garbage collection.
