# Project 3: input and sessions

Design: `docs/superpowers/specs/2026-11-30-opencode-parity-1-3-design.md`, lines 166–187. Implementation checklist; ticked items are implemented and covered by tests (checked 2026-12-03); unticked items are either untested or not manually checked in the TUI. See the parity table in the spec for detail.

- [x] Persist the last 50 submitted prompts, including user shell commands, in an owner-only history file. Navigate only at input boundaries. Test across restarts and with multiline drafts.
- [x] Add collapsed paste and external editor support. Keep full text behind paste markers; restore the draft if the editor exits unsuccessfully. Exercise both `$VISUAL` and `$EDITOR`.
- [x] Add explicit user shell execution from empty input. Show output and include it in the next request; distinguish typed commands from model tool calls.
- [x] Connect mid-turn input to the next model request and drain after-turn messages one at a time. Add queue editing and removal; interrupt during each queue phase and verify unsent drafts return exactly once.
- [x] Add frecency-ordered file completion respecting ignore patterns, initial-position agent precedence, line ranges and directories. Apply existing read permissions and limits before attaching content.
- [x] Share image handling between clipboard, paths, mentions and the read tool. Verify capability refusal, resizing, accounting and session-side storage after reopening.
- [x] Generate titles after the first turn. Share model fallback with compaction; verify an unloaded LM Studio model is never started, and disabling titles retains first-message naming.
- [x] Implement rename, fork at user message, Markdown/JSON export to file or clipboard, timeline and chat search. Reopen both fork and original to verify their histories remain independent.
- [x] Add session list filtering and confirmed deletion of a session and its children. Verify cancellation and isolation from unrelated sessions.
- [x] Make each assistant turn’s “Thinking” indicator expandable in the TUI. Start collapsed; let the user expand it during generation to follow provider-supplied thinking updates or summaries as they arrive, then collapse or reopen it after the response. Test toggling mid-stream without losing or duplicating text, and omit the toggle when the provider supplies no displayable thinking content.
- [x] Exercise the normal TUI paths, run vet and the full race suite, and record parity, startup and first-request measurements alongside Project 2 results. Keep merge and push separate from verification.
