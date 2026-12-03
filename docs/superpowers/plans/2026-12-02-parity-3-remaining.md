# Project 3: remaining work

Spec: `docs/superpowers/specs/2026-11-30-opencode-parity-1-3-design.md`, section "Project 3: input and sessions" (lines 166–187).
Source of this list: `project-3-handoff.md`. Earlier Project 3 work sits uncommitted in the working tree on branch `project-3`.

## Global Constraints

- No new tools: the built-in tool definitions must not grow (spec goal 4).
- Never load a model on LM Studio for titles or compaction; never ask the user. An unloaded or unusable model silently falls back to the current model.
- `"titles": false` keeps today's first-message titles.
- Do not `git commit`, `git push`, `git stash` or change branches. Leave `.DS_Store` files alone. The controller snapshots the tree.
- Tests: `go test ./...` and `go vet ./...` must pass; touched packages also pass with `-race -count=1`.

## Task 1: Delete sessions with their images

`Store.DeleteTree` (`internal/session/session.go`) removes each session's log but leaves the `<log>.images` directory beside it. Remove that directory too, for the session and every descendant, children before parents, so a failed deletion can be retried. Tests: images of the deleted session and its sub-agent children are gone; an unrelated session in the same project, and one with the same title in another project, keep both log and images; a cancelled confirmation in the TUI deletes nothing (check the existing ctrl+d confirmation path in `internal/ui/dialogs.go`; add a test if none covers cancel).

## Task 2: Model-written session titles

After the first turn completes, ask a model for a title using opencode's title prompt (`~/Documents/visual_code/opencode-ref/packages/core/src/session/title.ts`; copy the prompt text into `prompts/`). Run it in the background; never block the turn or the UI. Model choice: the agent named `title` (`agents.title.model`), else config `small_model`, else the current model. Share the selection and LM Studio "is it loaded" check with `compactionSummarizer` (`cmd/spring/compaction.go`): factor one helper both use; a model that is not loaded, unknown, unsupported, or cannot be checked in 2 s falls back to the current model (compaction keeps its one-time note for unusable models). Add config `"titles"` (default true) and `small_model` if missing, tolerant like other keys. With `titles: false`, or on any title-generation error, the first-message title stays. Clean the model's reply (strip thinking tags, quotes, whitespace; one line; 60-rune cap via `SetTitle`). Do not overwrite a title the user set with `/rename` meanwhile. Record usage like compaction does. Tests: fallback chain; unloaded LM Studio model never requested (mock server asserts no load/generation call to it); titles false; rename race.

## Task 3: Clipboard images with ctrl+v

ctrl+v with image bytes on the clipboard attaches them as `[Image N]`, the same way a pasted image path does today (`internal/provider/image.go`, `internal/ui/composer.go`). Read the clipboard through a small replaceable function: macOS `osascript` (PNG «class PNGf»), Linux `wl-paste --type image/png` or `xclip -selection clipboard -t image/png -o`; no image or tool missing → fall back to normal text paste. Scale to the existing `media.image` limits. A model configured as refusing images gets the refusal note, not a request: add a TUI test that drives ctrl+v through the app model and asserts the note text and that no image reaches the provider. Also a test that an accepted image is stored beside the session and survives reopening.

## Task 4: Session UI end to end

Add TUI-level tests (driving the app model like `internal/ui/undo_e2e_test.go`) for: `/rename` persists across reopen; session-list filter narrows and clears; `/timeline` jumps to the chosen message; `/find` finds text and reports no match; `/export md` and `/export json` to a file (content checked) and to the clipboard (OSC52 writer replaced); `/fork` at an earlier user message, then a new message in the fork and in the original — reopen both and assert their histories are independent and the fork stops at the chosen message. Fix any defect the tests expose.

## Task 5: Flaky UI test

One `internal/ui` test failed once in a full `go test ./...` run and passed on rerun. Find it (`go test ./internal/ui -count=10`, and with `-race`), find the cause, fix it without weakening the assertion.

## Task 6: Measurements and parity table

Measure against `6bd1f57` like the Project 2 table in `docs/superpowers/STATUS.md`: `--version`, `--print` start to first request, first request body bytes, system/tool tokens, binary size, 20 runs alternating, median and range. Add the table to STATUS.md and the spec goal-5 parity table (opencode features done / left / left out on purpose) for Projects 1–3. Run vet and the full race suite and record results.

## Task 7: Fork before the chosen message, like opencode

Today `Store.Fork` (`internal/session/session.go`) keeps the chosen user message and drops its reply, so continuing the fork sends two user messages in a row. Change `/fork` to opencode's behaviour: the fork holds the history *before* the chosen user message, and the chosen message's text (with its `[Image N]` / paste markers restored where the composer supports it, else plain text) is put into the input of the forked session for the user to edit and send. Forking at the very first message gives an empty fork with that text in the input. Keep the existing guarantees: parent and fork are independent after reopening; images the fork's history references still load after the original is deleted. Update `TestForkAtEarlierMessageIsIndependent` and the other fork tests to the new semantics (the fork stops *before* the chosen message), and add a test that the input holds the chosen text after `/fork` and that sending it produces a normal user→assistant alternation.

## Task 8: Resolve @path in mid-turn messages

Messages typed during a turn are delivered at the next model request by `messageQueue.deliver` (`internal/ui/message_queue.go`) as plain text; `@path` mentions in them are not resolved, unlike messages sent from an idle input. Resolve them the same way as a normal submission (same code path in `internal/project/mention.go` / the submission flow: permission-checked `read`, read limits, line ranges, folders), for both "next step" and "after turn" messages. A denied read leaves the text unattached exactly like an idle submission does. Tests: a next-step message with `@file` delivers the file content to the next request; a denied path attaches nothing and the denial note appears; an after-turn message behaves like an idle submission.

## Task 9: Click to open and close chat rows

A left click on a collapsible row in the chat opens or closes it, the same as moving the cursor there (alt+↑/↓) and pressing enter: the "Thinking" row (also while thinking still streams), tool blocks with hidden output lines (the "… (N lines hidden)" line and the header both count), compaction, undo and sub-agent rows. The click also moves the cursor to that row. A click elsewhere in the chat, on the sidebar, or on the input does nothing new. Mouse-wheel scrolling keeps working exactly as now. Map the click's screen position through the viewport's scroll offset to the transcript line, and the line to its item: have `chat.View` record each top-level item's first and last line (it already tracks `cursorLine`). Count a click only on button release without movement since the press, so the later text-selection feature (Project 4 backlog item 1: drag selects) can share the mouse handling. Tests: drive `tea.MouseMsg` press/release through the app model — click the think row while reasoning streams and its text shows; click again and it hides; click a folded tool block and the hidden lines show; a click after scrolling hits the right row; a click on a non-collapsible row or the sidebar changes nothing; wheel events still scroll.

## Task 10: Tests for the Project 3 features that have none

Task 6 found these Project 3 features implemented but without dedicated tests. For each, add a test that drives it the way a user would (through the app model where it is UI behaviour, like `internal/ui/undo_e2e_test.go`), and fix any defect the test exposes:
- Long pastes collapse to `[Pasted ~N lines]` in the input and are sent in full; several pastes in one message; editing around the marker.
- `/editor` opens the text in `$VISUAL`, else `$EDITOR` (use a stub script as the editor); the edited text replaces the input; an editor that exits non-zero restores the draft unchanged.
- `!command` on an empty input runs the user's own command with no permission rules, shows the output, and the output is included in the next model request; it is shown as the user's command, not as a model tool call; it lands in prompt history.
- After-turn messages (`ctrl+q` / `/queue`) are sent one at a time in order after the turn; `/queued` edit and remove work; interrupting puts all waiting messages back in the input exactly once.
- `@` picker: honours `.gitignore`, lists recently used files first, lists agents too only at the very start of the input, and an agent wins over a file of the same name.
- Images: a large image is scaled down to the `media.image` limits; image tokens are estimated and counted in usage; an image stored beside the session loads after reopening.
Then tick the matching items in `docs/superpowers/plans/2026-12-02-parity-3-input-sessions.md` and update the parity table rows (spec "Parity table (goal 5)") from "done, untested"/"partly" to "done" where now true.

## Task 11: Interactive smoke check

The controller drives the real `spring` binary in a terminal (tmux) against a local mock OpenAI-compatible server with a temp HOME: send a message, see the Crush-style tool blocks and footer, open a Thinking row by keyboard and by click, queue a mid-turn message, `/fork`, `/export`, ctrl+v of a text paste. Record what was checked and any defect in STATUS.md; defects become fixes before the final review.
