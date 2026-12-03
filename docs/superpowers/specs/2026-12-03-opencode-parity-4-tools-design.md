# opencode parity, project 4: tools and chat polish

**Date:** 2026-12-03
**Branch:** `project-4`
**Compared with:** opencode-ref, in `~/Documents/visual_code/opencode-ref` (read-only). Tool code is in `packages/core/src/tool/plugin/*.ts`, with prompt text in `packages/core/src/tool/*.txt` and the model policy in `packages/core/src/tool/model-policy.ts`. Where this document says "as opencode", the code there settles details.
**Extends:** `2026-11-30-opencode-parity-1-3-design.md` (Projects 1–3, merged to `main` as PR #2, `0740040`). Its non-goals and anti-goals still hold, except goal 4 ("tool definitions don't grow"), which this project lifts on purpose (see Goals).

## Intent

Projects 1–3 made springcode's config, long sessions and input behave like opencode's. Project 4 adds the tools opencode has and springcode lacks, and fixes the chat details the owner listed on 2026-12-02 (`plans/project-4-backlog.md`). The owner cares about request overhead, so each new tool is short, can be switched off on its own, and the cost is measured at the end.

The effort is seven projects: 1–3 done; **4 tools (this document)**; 5 commands, agents, CLI; 6 providers, MCP, Code Mode; 7 themes, keybinds, leftovers.

## Decided

- **Project 4 = opencode's tools that springcode lacks, plus the seven backlog items.** All seven are in scope. Backlog items 3 and 4 are partly done by the Crush-style restyle (tool blocks with status icon, shaded output folding after 10 lines, turn footer, click-to-toggle rows); only what is left is built.
- **New tools:** `webfetch`, `todowrite`, `question`, `apply_patch`, and background mode for `shell`.
- **LSP diagnostics after edits** is the last feature task and is gated on its own: if it does not meet its checks it is cut, and the rest ships.
- **Not in Project 4:** MCP resources (`mcp-resource.ts`; Project 6), session search (`session-search.ts`), image and video generation (`image-generate.ts`, `video-generate.ts`), artifacts, automation, Code Mode and the `cd`, `machine`, `opencode`, `session-interrupt` tools. Hosted or server-side features are non-goals. They are listed in the parity table.
- **Every new tool** has a description of a few sentences, an input schema with short property descriptions, can be switched off through the existing `tools` config and an agent's `tools` map (the same name rules as today: an exact name, then a glob), and is subject to a permission rule of its own name.
- **Order of work:** backlog items that fix existing UI first (1 to 4), then 5 and 6, then the new tools, then 7, then LSP, then measurements. Item 5 comes before the new tools so their prompt text uses placeholders from the start.
- **Owner's run preferences stay:** Sonnet builds and reviews, no stopping for routine choices, nothing is committed, pushed or merged without asking.

## Approaches

| Question | Considered | Chosen and why |
|---|---|---|
| Text selection in a mouse-reporting TUI | turn mouse reporting off (loses wheel scrolling and click-to-toggle); hold shift to bypass (terminal-dependent, the owner has to know); select inside the app with press, drag and release, and copy by OSC 52 | **In-app selection**: opencode does it, wheel and clicks keep working, and the OSC 52 writer already exists (`/export … clipboard`) |
| Picker search | a filter box in each dialog; type-to-filter in the shared list dialog | **One shared filter in the list dialog**: typing filters, no `/` first; the dialogs differ only in item type |
| Prompt placeholders | `text/template`; `${TOOL:name}` and `${IF:name}…${END}` with `strings.NewReplacer` and a small scan | **Replacer-style placeholders**: no template engine, an unknown placeholder fails a test |
| Escaping harness tags in instruction files | strip the tags; HTML-escape them (`&lt;`); put a backslash before the `<` | **Backslash before the `<`**: the text stays readable, the harness no longer sees a tag, and ordinary markup is untouched |
| Todo tool | `todoread` and `todowrite`; one tool | **One tool, `todowrite`, as opencode** (`todo.ts`): the list is sent whole and replaces the old one, so no read tool is needed |
| Patch tool name | `patch` (opencode's name), `apply_patch` | **`apply_patch`**: the name GPT-5 models are trained on. The config names `patch` and `apply_patch` already map to the `edit` permission, so both spellings work in `tools` and `permission` |
| Background shell | extra tools to read and kill; opencode's single flag with a notice | **The `background` flag and a completion notice, as opencode** (`shell.ts`): output goes to a file the model reads with `read`. No extra tool definitions. The user can stop a job from a list |
| Web search | port opencode's `websearch` | **Left out on purpose**: opencode's providers (`plugin/websearch/*.ts`: Exa, Tavily, Parallel, Firecrawl, Tinyfish) are third-party hosted services; Exa's keyless endpoint is a hosted MCP server with a shared quota. springcode names no hosted service. `webfetch` covers pages the user or model already has a URL for |
| Stall check | always on; opt-in | **Opt-in**, as the backlog says: it costs an extra model call |
| LSP | port opencode's LSP; minimal client in Go | **Minimal client**: opencode-ref has only the `lsp` config schema (`packages/schema/src/config/lsp.ts`) and no client to port, so springcode writes a small stdio client that asks for diagnostics after an edit |

## Chat fixes (backlog 1 to 4)

### Text selection (backlog 1)

- Press, drag and release in the chat area selects text. The selection is highlighted (reverse video) while dragging and stays highlighted until the next click, key or scroll.
- On release the selected text goes to the clipboard by OSC 52, through the writer `/export … clipboard` uses, and a short note "copied N characters" shows in the status area for about two seconds. A click without a drag copies nothing and still toggles a row, as today. A drag that starts on a row header does not toggle it.
- The text is **as displayed**: no sidebar, borders, the orange left bar, or padding. Lines that a word wrap split are joined again, so a wrapped paragraph copies as one line; lines the author broke stay broken. Code blocks keep their line breaks and indentation. Text selected across several rows (a reply, a tool row, a code block) joins with newlines.
- To make this possible, each rendered chat line keeps a small record of the plain text it shows, a flag that says whether it continues the line above (a soft wrap), and its screen columns of content. Selection maps screen cells to these records.
- Mouse-wheel scrolling keeps working. While a drag is held near the top or bottom edge of the chat, the view scrolls one line per tick and the selection extends. If the chat grows while the selection is held, the selection stays on the same text, not the same screen rows.
- The selection is limited to the chat area; a drag that leaves it clamps to the nearest chat cell.

### Picker search (backlog 2)

- In the model picker (ctrl+o, `/model`), typing filters the list. A match is a case-insensitive substring of the model name, the model id or the provider name; if the substring finds nothing, a fuzzy subsequence match is tried on the same text. Matches sort with exact-substring first, then by the existing order.
- Backspace edits the filter. Esc clears a non-empty filter; with an empty filter Esc closes the picker. The cursor always sits on a visible row; when the filter changes it moves to the first match. Enter picks the highlighted row. With no match the list shows "no matches".
- Mouse: a click on a row picks it, the wheel scrolls the list.
- The session list, agent picker, `/queued` and `/timeline` get the same behaviour from one shared filter in the list dialog (`internal/ui/dialogs.go`); `FilterValue` of each item type says what is searched. The session list's existing filter keys keep working.

### Chat tidy leftovers (backlog 3)

Done already by the restyle, to be checked and not rebuilt: one indent under the left bar for thinking, tool rows and reply, and the turn footer. What is left:

- **Inline code** renders in a code colour with no background and no padding, so `go.mod` in `(go.mod, go.sum)` leaves the surrounding punctuation tight. Fenced blocks keep their shaded box.
- **An unclosed backtick** is literal text: the renderer never swallows the rest of a reply, and a reply that ends inside an open code span or fence still shows everything after it.
- **Leaked tool-call text** such as `<<<Tool_CALL>>> {…} <<<END_Tool_CALL>>>` (also `<tool_call>…</tool_call>` and a bare `{"name":…,"arguments":…}` block that fills the whole reply) renders dimmed as code, with the line "tool call written as text, not run". It is never executed.
- **Turn order and spacing**: within one turn the order is thinking, tools, reply, then one footer line, all at one indent, with one blank line between a user message and the reply and between turns. A turn whose model emits text before a tool call keeps that text above the tool row in order of arrival, but the footer is always last. Lists and paragraphs inside a reply keep their Markdown spacing.
- Golden tests render turns with inline code, a list, a tool row, a leaked tool-call block and an unclosed backtick at widths 60 and 100.

### Tool output (backlog 4)

Done already: a tool row shows a status icon and a shaded output box that folds after 10 lines, toggled by the row cursor, enter or a click. What is left:

- **Config** `"tui": {"tool_output": "collapsed" | "expanded" | "errors"}` (default `collapsed`). `errors` expands only failed calls. A bad value falls back to `collapsed` with a note, and the effective value shows in `/config`. A row the user toggled keeps its state regardless of the config.
- **Collapsed hint** on every row: `▸ 12 lines`, or `exit 1` / the first line of the error for a failed call, so errors are visible without expanding.
- **Cap** on an expanded output: `"tui": {"tool_output_lines": N}` (default 200, like `thinkMaxLines`; minimum 10), with a `+N more lines` tail. ANSI escapes and other control characters are stripped before display.
- Covers shell, read, grep, glob, list, edit and write results, MCP results, `webfetch`, `question` answers, and sub-agent results.
- Display only: nothing in what the model receives or the session stores changes. A row can be toggled while the tool is still streaming and after reopening a session. Toggling never duplicates or drops lines, at narrow widths too.

## Prompt placeholders (backlog 5)

- Prompt files may contain `${TOOL:read}`, replaced by the name the request actually sends for that tool, and `${IF:shell}…${END}`, which keeps its content only when that tool is in the request. A conditional line that ends up empty is removed with its newline. Conditionals do not nest.
- Applies to `prompts/system.txt`, `plan.txt`, all `prompts/tools/*.txt` descriptions, and agent prompts (a file-defined agent's prompt is rendered the same way; `${TOOL:…}` there is optional, plain text keeps working).
- Rendering takes the list of tool names in the request. Today `plan.txt` says "edit and write are unavailable" and `edit.txt` refers to "read output"; they become `${TOOL:edit}` and `${TOOL:read}` with the sentence wrapped in `${IF:…}`.
- A placeholder naming a tool that does not exist in the built-in set, a missing `${END}`, or a stray `${END}` fails a test, so it cannot reach the model. A runtime miss (a configured-off tool) drops the text, never prints the raw placeholder.
- The context breakdown's System row measures the rendered text.

## Instruction escaping (backlog 6)

- `instructions.Render` escapes, in each file's content, the opening `<` of every harness tag by writing `\<` (a backslash before it), case-insensitive and allowing spaces inside the tag (`< SUMMARY >`, `</Summary>`). A line that begins with `Instructions from:` gets a backslash at its start. Everything else passes through byte for byte, so `<div>` and fenced code are untouched.
- The harness tags are listed once, in one package-level list shared by the code that writes them (compaction's checkpoint, summary and template tags, and `system-reminder`-style tags the harness adds), so a new tag is covered by adding it there. A test fails if a tag written by the harness is missing from the list.
- The System row of the context breakdown measures the escaped text, which is the text sent.

## Tools

All tools below follow the existing `tool.Tool` interface (`internal/tool/tool.go`): `Def`, `Requests` (what permission is needed) and `Run`. Descriptions are short and use placeholders (backlog 5).

### todowrite (`todo.ts`, `todowrite.txt`)

- Input: `todos`, an array of `{content, status}`, status one of `pending`, `in_progress`, `completed`, `cancelled`. The list replaces the previous one on every call. Result text as opencode's `summarize`: `Todos updated: 2/5 completed, 1 in progress, 2 pending. In progress: "…"`, or `Todos cleared` for an empty list.
- Description: opencode's `todowrite.txt` (about 90 words): use it for tasks of three or more steps, send the whole list, mark items `in_progress` and `completed` as work happens.
- **Off by default**, as opencode (its `todo` flag is opt-in only). Turned on with `"tools": {"todowrite": true}` in the config or an agent's `tools` map, and `/config` shows the state. Permission `todowrite` defaults to allow and needs no prompt.
- The list is kept with the session (an event in the session log, so it survives reopening and `/undo` rolls it back with its step) and shown in a sidebar section "Todo" (hidden while there is no list): `[x]` completed, `[•]` in progress, `[ ]` pending, `[-]` cancelled. The tool row in the chat shows the same list as its output.
- Sub-agents have their own list; only the main agent's list shows in the sidebar.

### question (`question.ts`)

- Input: `questions`, one or more of `{question, header (max 30 chars), options: [{label, description}], multiple?}`. Result text as opencode: `User has answered your questions: "<question>"="<answers joined by ", ">", …. You can now continue with the user's answers in mind.` An unanswered question reads `Unanswered`.
- A dialog shows one question at a time with the header, the question, the options (arrows and enter, space toggles when `multiple`), and a last entry "Type your own answer" that opens a one-line input. Several questions show in order; esc dismisses all. A dismissal ends the call with the error "The user dismissed this question" for the model, and the turn goes on.
- Description: opencode's text, shortened; the "type your own answer" option is added by the UI, so the model must not add one.
- **Not available without a user to ask:** in `--print` and other non-interactive runs, and in sub-agents, the tool is not offered; if called anyway it returns the error "question is not available here: no user to ask. Decide yourself and say what you assumed." The turn does not stall while waiting; while the dialog is open the stall check (below) never runs.
- The tool row shows the questions and the chosen answers. A permission rule `question` exists and defaults to allow.

### webfetch (`webfetch.ts`, `html-markdown.ts`)

- Input: `url` (http or https), `format` (`text`, `markdown`, `html`; default `markdown`), `timeout` in seconds (default 30, maximum 120). Description: one short paragraph, read-only, use a more targeted tool when one exists.
- Behaviour as opencode: the fragment is dropped; a URL with a user name or password, or another scheme, is refused. Request headers: a browser-like `User-Agent`, `Accept` weighted by format. A 403 with `cf-mitigated: challenge` is retried once with a plain `User-Agent`. Redirects are followed by the tool, at most 10, and **each target is checked against the permission rules before it is requested**; a denied target stops the call.
- Limits: response body at most 5 MiB (`MAX_MARKDOWN_BYTES`); a larger declared or streamed body fails with "Response too large". Only textual content types; images and other binary types fail with "Unsupported fetched … content type". Time limit applies to the whole call.
- HTML to markdown: headings, paragraphs, lists, links, emphasis, code and pre blocks, tables to simple rows; `script`, `style`, `noscript`, `iframe`, `object`, `embed` are dropped. `text` format extracts the text with the same skips. Non-HTML text is returned as is. The result is capped for the model like other tool output (the existing truncation), and the chat row folds.
- Permission: action `webfetch`, resource the URL as written. "Allow always" saves the site (`https://host` and `https://host/*`), as opencode's `Permission.site`; a URL with credentials, whitespace, `*` or `?` saves only itself or nothing. In auto mode `webfetch` is allowed unless a rule says otherwise, like other read-only tools; in manual mode it asks.
- Sub-agents may use it; MCP and Code Mode are not involved.

### Background shell (`shell.ts`)

- `shell` gets two optional properties: `background` (boolean: run and return at once; the description says no `&` is needed and not to poll) and keeps `timeout` (milliseconds; for a foreground command the existing behaviour, for a background one it stops the job when it expires; default for background jobs none, up to the session's end).
- A background call returns at once with `Command started in the background (shell ID: sh1, pid N). Output: <path>. You will be notified when it exits. Do not start another copy and do not poll.` The command's combined output is written to a file in a per-session temp directory (removed with the session's other temp data, mode 0600). The model reads it with `read` (and its normal limits); there is no extra read or kill tool, as opencode.
- When the job ends, the harness adds a message to the next model request (the existing inbox used for sub-agent reports): `Background shell sh1 finished: exit 0 after 12 s. Output: <path>` with the last 20 lines of output. If the model is idle (no turn running), the notice starts no turn by itself; it is delivered with the user's next message and shows as a dimmed row in the chat.
- The chat row of a background shell shows the live tail of the output (last 10 lines, updating), the elapsed time and a spinner until the job ends, then the exit status. It follows the collapse rules of the other rows.
- **Stopping jobs:** a `/shells` list shows running and recent jobs (command, state, elapsed); enter on a running job asks to stop it (SIGTERM to its process group, SIGKILL after 3 seconds). Quitting springcode stops all background jobs of the session the same way. `/undo` does not stop jobs; the harness refuses `/undo` while a job runs the same way it refuses while sub-agents run.
- Permission and rule checks are exactly the foreground ones (`shellscan`); `background` changes nothing about what is allowed. Sub-agents may not start background jobs (the property is dropped from their schema), so a job always has the main session to report to.
- Limits: at most 8 running jobs per session (the 9th call fails with a message naming the limit); output file capped at 10 MiB, after which the file stops growing and the notice says it was cut.

### apply_patch (`patch.ts`, `patch.txt`, `patch-grammar.txt`)

- Input: `patchText`, the whole patch in opencode's format: `*** Begin Patch` … `*** End Patch`, with `*** Add File: <path>` (every line prefixed `+`), `*** Delete File: <path>`, `*** Update File: <path>` with an optional `*** Move to: <path>` and `@@ [context]` hunks whose lines start with a space, `-` or `+`, and an optional `*** End of File`. Description: opencode's `patch.txt` (about 250 words), with the grammar in `patch-grammar.txt` kept in the file but not sent (the grammar is for providers with free-form tools; springcode sends a JSON function).
- **Which models get it**, as `model-policy.ts`: a model gets `apply_patch` instead of `edit` and `write` when its id or model id, lower-cased, contains `gpt-` and does not contain `oss` or `gpt-4`. Every other model gets `edit` and `write` and no `apply_patch`. The decision is made per request from the current model, so switching models switches the tool set.
- **Configurable:** `"tools": {"apply_patch": true}` forces the patch tool on and `edit` and `write` off for any model; `"apply_patch": false` forces `edit` and `write`. An explicit `"edit": true` or `"write": true` alongside `apply_patch: true` keeps both sets. An agent's `tools` map is applied after the policy, so an agent that turns `edit` off still has no way to change files except `apply_patch` if the policy gave it.
- Behaviour: the patch is parsed and **checked completely before any file is touched**: every path resolved and permission-checked (the `edit` permission, one request per file, plus the external-directory rule), every update's context found exactly once in the current file (a hunk that matches nowhere, or in several places, fails with the file and the hunk), no path named twice in conflicting ways. Only then are the files written; a failure part-way reports "Completed before failure: …" as opencode and the snapshot for `/undo` covers the files already written. Line endings and a leading BOM of an updated file are kept. A move renames the file after the content is applied.
- The result lists each file with its action (`A path`, `M path`, `D path`, `R old -> new`) and the permission dialog and chat show the unified diff of every file (the existing `Previewer` and `Diff`).
- Plan mode never offers it; the existing plan-mode filter for `edit` and `write` covers `apply_patch` too.

## Stall check (backlog 7)

- Config `"stall_check": {"enabled": false, "model": "<provider/model>", "max_retries": 1}`. Off by default; `model` defaults to the session model (the same "is it loaded" fallback as titles and compaction: an unloaded LM Studio model is never started for this); a bad value falls back to off with a note; `/config` shows it.
- After a turn that ends with text and no tool calls, the last few messages (about 6, tool calls and results trimmed to their names and a first line) go to the classifier with `prompts/stall.txt`. The classifier is told it is not the agent and replies with one JSON object `{"stalled": bool, "reason": "…"}`. "Stalled" means: described an action without calling the tool; asked permission for an obvious next step; stopped while work clearly remained; claimed success that no tool output supports.
- If stalled, a short system note with the reason and "continue" is added and one more turn runs, at most `max_retries` per user prompt. Never when the user interrupted the turn, in plan mode, in a sub-agent, while a question dialog is open, or when the last message waits on a background job.
- The chat shows a dimmed row `stall check: continued — <reason>`; its tokens are counted in usage as kind `stall`.
- Malformed output, a timeout (15 s) or a provider error means "not stalled": the turn ends normally and the log gets a note.

## LSP diagnostics (separately gated)

opencode-ref has only the config schema for LSP (`packages/schema/src/config/lsp.ts`: `lsp` is `false`/`true` or a map of server name to `{command[], extensions[], env, initialization, disabled}`); there is no client to port. Project 4 builds a minimal one and leaves the rest for Project 7.

- **Config as opencode:** `"lsp": false` turns it off; a map names servers: `{"gopls": {"command": ["gopls"], "extensions": [".go"]}}`; `{"disabled": true}` removes a server; `env` and `initialization` are passed to the server. A bad entry is skipped with a note, and `/config` shows each server and its state. With `lsp` absent, one default is tried: `gopls` for `.go` files when it is on `PATH`. Nothing else is bundled; other languages need a config entry.
- **When:** after `edit`, `write` or `apply_patch` changes a file whose extension a server claims. The server for that extension starts on first use (stdio, `initialize`, with the project root as workspace), stays running for the session, and stops on quit. Start is bounded to 10 seconds; failure marks the server broken for the session, with one note.
- **What:** the tool sends `didOpen` or `didChange` with the new content, waits up to 3 seconds for `textDocument/publishDiagnostics` for that file to settle, and appends to the tool's result at most 10 **error-severity** diagnostics that are new compared with those reported for that file before the edit: `LSP errors in path: line:col message`. No errors adds nothing, so the common case costs no tokens.
- **Limits:** only errors, only the edited file (no project-wide check), one server per extension, UTF-8 positions converted from the server's UTF-16 offsets, no code actions, hover, definition or symbols tools.
- **Left for Project 7:** more bundled servers and installing them, diagnostics for other files, LSP-backed navigation tools.
- If it cannot be made reliable within its task (the server hangs the tool, or the tests flake), it is cut and recorded as "left" in the parity table.

## Goals

1. Each of the seven backlog items works as written in its section above, with the checks listed in the plan.
2. `webfetch`, `todowrite`, `question`, `apply_patch` and background `shell` behave as opencode's, except where this document says otherwise, and each can be switched off by name.
3. **Request overhead is measured, not hidden.** Goal 4 of Projects 1–3 ("tool definitions don't grow") is lifted for this project only. In exchange every new tool's description is short, the default tool set stays small (the table in the plan's last task shows the bytes), `todowrite` is off by default, and `apply_patch` replaces `edit` and `write` rather than adding to them. The last task measures the first request (system message and tool definitions, bytes / 4) for the default tool set and for the full set, against `0740040`, using the method of STATUS.md's Project 3 table, and records it.
4. No tool name in any prompt text names a tool that the request does not send.
5. At the end: the parity table below filled in, and `go vet ./...`, `go test -count=1 ./...` and `go test -race -count=1 ./...` recorded.

## Non-goals

- `websearch` (hosted providers), MCP resources and prompts, session search, image and video generation, artifacts, automation, Code Mode, `cd`, `machine` and `opencode` tools.
- LSP beyond edit-time error diagnostics.
- Anything from Projects 5 to 7.
- Moving instructions into the first user message (considered in the backlog, left out).

## Anti-goals

- A tool the model can call but the user can't switch off.
- Prompt text that names a tool the request does not send.
- A new tool that can bypass a permission rule: `webfetch` redirects are checked at every hop; `apply_patch` checks every file before writing; background `shell` is checked like foreground `shell`.
- A model waiting forever on a dialog no one can see (`question` without a user, a stall check during a question).
- Tokens sent that the context breakdown does not show.
- Selection that copies the sidebar, borders or hard wraps.

## Constraints

- Go and the existing stack. No new module is expected: HTML to markdown is written with `golang.org/x/net/html` if it is already in `go.sum` through an existing dependency, otherwise with a small tokenizer of our own; the controller decides before the task starts. The LSP client is hand-written JSON-RPC over stdio.
- Prompt text adapted from opencode (MIT) goes in `prompts/` with credit in `CREDITS.md`.
- Tests use the mock server, a local `httptest` server for `webfetch`, a fake language server (a Go test binary) for LSP, and never the owner's models or real HOME.
- Each task ends with tests passing; the last task updates the README, `/help` and `STATUS.md`.

## Parity table (goal 5)

Written 2026-12-03 at the end of Project 4's implementation, from the code and its tests, not from this design. "done" means the feature exists and a test covers it; a gap is listed as left. Project 4 is not yet reviewed as a whole, committed or merged. The size of what it adds to every request is in `STATUS.md` (measurements).

### Owner backlog

| Feature | State |
|---|---|
| 1. Select text in the chat (drag, highlight, copy on release with OSC 52, wrap rejoined, wheel and edge scroll, click without drag toggles) | done (`TestDragCopiesPlainReplyWithoutBar`, `TestWrappedParagraphCopiesAsOneLine`, `TestDragAcrossReplyToolAndCode`, `TestClickDoesNotCopyButToggles`, `TestSelectionWheelStillScrolls`, `TestDragAtBottomEdgeScrollsAndExtends`, `TestCopyNoteShowsAndExpires`); checked in a pseudo-terminal. Left: a note starting with a glyph and a space loses it on copy; text over 100 KB is not copied; a tab counts as one cell |
| 2. Search in pickers (model, sessions, timeline, shells: typing filters, backspace, esc clears then closes, click and wheel) | done (`TestFilterItems`, `TestPickerTypeFilters`, `TestPickerEscClearsThenCloses`, `TestPickerEnterPicksHighlighted`, `TestPickerNoMatches`, `TestPickerClickAndWheel`, `TestSessionListTypeFiltersAndCtrlD`, `TestTimelineTypeFilters`, `TestShellsListFilterAndStop`). The agent picker and `/queued` are not list dialogs and take no filter |
| 3. Tidier chat (light inline code, leaked tool-call text dimmed with a note, unclosed backtick literal, one turn order and spacing) | done (`TestInlineCodeHasNoBackgroundOrPadding`, `TestUnclosedBacktickIsLiteral`, `TestLeakedToolCallRendersDimmed`, `TestLeakedToolCallStoredTextUnchanged`, `TestTurnOrderThinkingToolsReplyFooter`, `TestTurnSpacing`, `TestChatGoldens`). Left: a lazy leak pattern can swallow a real closing tag after an in-code opener; indented and blockquote fences are not tracked |
| 4. Tool output in rows, expandable; `tui.tool_output`, `tui.tool_output_lines`; hints; cap; ANSI cleaned; display only | done (`TestToolOutputModes`, `TestToolOutputErrorsModeOpensErroredCall`, `TestToolHints`, `TestToolOutputCap`, `TestToolOutputIsCleaned`, `TestToolToggleWhileStreaming`, `TestToolRowsFromHistoryCollapse`, `TestToolOutputConfigDoesNotChangeSessionOrRequest`, `TestConfigShowsToolOutputValuesAndNotes`, `TestTUIBadValuesFallBackWithNote`). The `▸ N lines` hint shows only when lines are hidden |
| 5. Tool names in prompts follow the tools sent (`${TOOL:}`, `${IF:}`; unknown placeholder fails a test) | done (`TestRenderTool`, `TestRenderIf`, `TestEmbeddedTextsAreValid`, `TestFullSetRendersAsBefore`, `TestNoAbsentToolNamed`, `TestPlanLineNamesOnlyExistingTools`, `TestAgentPromptRendered`, `TestUserTextNotRendered`). Plan mode keeps "edit and write are unavailable" (it names the tools withheld) |
| 6. Instruction files cannot forge harness framing (tags and `Instructions from:` lines escaped; tag list shared) | done (`TestRenderEscapesHarnessFraming`, `TestRenderPassesOtherTextUnchanged`, `TestEscapedOutputHasNoHarnessTag`, `TestSourcesUseOnlyHarnessTags`, `TestCheckpointTagsAreHarnessTags`, `TestEscapedInstructionsSentAndMeasuredOnce`). Left: the tag scan sees only tags right after a quote, and misses unclosed or self-closing ones |
| 7. Stall check at turn end (`stall_check`, opt-in; classifier prompt; one more turn at most `max_retries`; chat row; usage kind) | done (`TestStallOffByDefault`, `TestStallKindsContinueOnce`, `TestStallMaxRetriesTwo`, `TestStallRetriesAreCountedPerPrompt`, `TestStallGenuineStops`, `TestStallVerdictFailuresEndTheTurn`, `TestStallNeverInPlanModeOrSubAgent`, `TestStallNeverWhenInterrupted`, `TestStallNeverWithRunningJob`, `TestStallNeverWhileQuestionOpen`, `TestStallUsageKind`, `TestStallEventRow`, `TestStallDefaultsOff`, `TestStallBadValuesFallBackWithNote`, `TestStallPrompt`). Left: a message queued in the UI is not seen by the guard (at most 15 s and one extra turn); no test for cancel during the classifier call; the reason text is not bounded |

### Tools

| Feature | State |
|---|---|
| `webfetch` (markdown, text or html; 5 MiB, 30 s default; redirects checked; Cloudflare retry; per-URL permission, "always" saves the site) | done (`TestWebFetchMarkdownDefault`, `TestWebFetchTooLarge`, `TestWebFetchTimeout`, `TestWebFetchRedirects`, `TestWebFetchRedirectChecked`, `TestWebFetchCloudflareRetry`, `TestWebFetchPermission`, `TestHTMLToMarkdownGolden`, `TestHTMLHostileNesting`, `TestHTMLParserBypasses`, `TestWebfetchAsksInManualMode`, `TestWebfetchRedirectDeniedByRule`, `TestSite`). Left: redirect hops after an approved first hop are checked against `deny` only; fetched text is not escaped for harness tags (as for every tool result); no JavaScript, no pages behind logins |
| `todowrite` (off by default; list stored per session, sidebar section, chat row) | done (`TestTodoReplaces`, `TestDefaultOff`, `TestTodowriteIsOffByDefault`, `TestGlobalToolsTurnTodowriteOn`, `TestTodowriteRunsWithoutAskingAndIsStored`, `TestTodosLastListWinsAndSurvivesReopen`, `TestTodosUndoRestoresPreviousList`, `TestSidebarTodoSection`, `TestTodoToolRowShowsTheList`, `TestPrintTodowriteOffByDefault`). A forked session starts with an empty list; an explicit permission `{todowrite: allow}` also turns the tool on |
| `question` (UI dialog: options, several answers, own answer; interactive runs only; not for sub-agents) | done (`TestQuestionResultText`, `TestQuestionValidation`, `TestQuestionAnswered`, `TestQuestionDismissedContinuesTurn`, `TestQuestionNotInteractive`, `TestSubAgentsDoNotGetQuestion`, `TestQuestionSelectOne`, `TestQuestionMultiple`, `TestQuestionCustomAnswer`, `TestQuestionEscDismisses`, `TestQuestionChatRowShowsAnswers`, `TestPrintHasNoQuestionTool`). Left: no test for two questions queued behind a permission prompt; a custom answer cannot be un-picked; an empty option label is accepted |
| `apply_patch` and the model policy (opencode's patch format; offered instead of `edit` and `write` to `gpt-5` and later; `tools` map decides otherwise; one permission per file; snapshotted and undoable) | done (`TestParsePatchValid`, `TestParsePatchInvalid`, `TestPatchAddDeleteUpdateMove`, `TestPatchWritesNothingWhenPhaseOneFails`, `TestUsesPatch`, `TestPolicyChoosesFileTools`, `TestPolicyConfigForcesBothWays`, `TestPolicySwitchesWithModelPerRequest`, `TestPlanModeHidesApplyPatch`, `TestPatchDeniedFileBlocksWholePatch`, `TestApplyPatchIsSnapshotted`, `TestUndoAfterMultiFilePatch`, `TestPatchGoldenRequest`, `TestToolsApplyPatchSwitch`). The tool is named `apply_patch`, with opencode's `patchText` input (opencode: `patch`). Left: locating a hunk is a little less forgiving than opencode's fuzzy search |
| Background `shell` (`background: true`, log file, exit notice, at most 8, `/shells`; no read or kill tool, as opencode) | done (`TestBackgroundStartResult`, `TestBackgroundLimitOfEight`, `TestStopEscalatesToKill`, `TestStopAllLeavesNoProcess`, `TestBackgroundNoticeReachesNextRequestOnce`, `TestNoticeStaysWithItsSession`, `TestSubAgentHasNoBackground`, `TestShellsListFilterAndStop`, `TestQuitStopsAllJobs`, `TestUndoRefusedWhileJobRuns`, `TestPrintBackgroundJobStoppedAtEnd`). Jobs belong to the session that started them and keep running across `/new`. SIGHUP and SIGTERM stop jobs before exit (`TestPrintSignalStopsBackgroundJob`; `kill -9` still leaves them). Left: a symlink at the log path is followed; the end notice of a session locked by another process stays in memory |
| LSP diagnostics after `edit`, `write`, `apply_patch` (`lsp` block as opencode's schema; gopls default; minimal stdio client) | done (`TestLSPTable`, `TestLSPServerFields`, `TestHandshake`, `TestSameErrorNotReportedTwiceAndFixedNotReported`, `TestTruncatedToTen`, `TestCrashMarksBrokenWithOneNote`, `TestStopShutsDownAndLeavesNoProcess`, `TestWriteEditPatchAppendDiagnostics`, `TestPostWriteHook`, `TestConfigListsLanguageServers`, tests run against a fake server). Left: hover, definitions, rename, completion and other requests (Project 7); a 2 s write stall during indexing with a frame over 64 KB loses diagnostics for the session; a first edit reports a file's existing errors once |
| `websearch` | left out on purpose (hosted third-party providers) |
| MCP resources (`mcp-resource.ts`) | left (Project 6) |
| Session search (`session-search.ts`), `session-interrupt`, `cd`, `machine`, `opencode` tools | left out on purpose |
| Image and video generation, artifacts, automation, Code Mode | left out on purpose (hosted or Project 6) |
| Deny rules hiding tools from the model | left (a `deny` rule does not remove a tool from the request; candidate for Project 7) |

## Calls made during design (owner may correct)

- `todowrite` is off by default, as opencode; the owner enables it with one config line.
- The patch tool is named `apply_patch` (opencode: `patch`); the model policy is opencode's.
- Background shell has no read or kill tool, as opencode; the model reads the output file with `read`, and only the user stops a job.
- Selection copies on release without a confirmation, as opencode.
- `question` is not offered to sub-agents or in non-interactive runs.
- LSP is minimal and gated; only `gopls` is a default.

## Left to the builder

Package layout; how the chat keeps its per-line text records; fuzzy matching details; the HTML parser; the todo event format; the shape of the `/shells` dialog; the LSP client's structure; test structure; commit boundaries.
