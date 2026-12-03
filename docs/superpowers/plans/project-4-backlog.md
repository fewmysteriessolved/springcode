# Project 4: items requested by the owner (2026-12-02)

Not yet planned in detail. When Project 4 starts, these go into its plan alongside the opencode parity items for that project.

## 1. Select text in the chat and copy it automatically

Highlighting or selecting text in the chat window doesn't work today. Mouse reporting (used for scrolling) captures drags, so the terminal can't select.

- Drag with the mouse to select text in the chat. Show the selection highlighted.
- On release, the selected text goes to the clipboard automatically, as in opencode (OSC 52, the same writer `/export … clipboard` uses). Show a short "copied" note.
- Copy the text as displayed, without the sidebar, borders, the left bar or padding. Lines a word wrap split become one line again.
- Mouse-wheel scrolling keeps working, and a click without a drag doesn't copy.
- Check: drag across a reply, a tool row and a code block. Then check across a wrap and while the chat scrolls.

## 2. Search in the model picker

The model picker (ctrl+o, `/model`) only takes arrow keys.

- Typing filters the list (a case-insensitive substring of model name, model id or provider, and fuzzy matching if cheap). Backspace edits the filter and esc clears it, then closes.
- The cursor stays on a visible row. Enter picks the highlighted model. With no match, the picker says so.
- Also allow mouse: click to pick, wheel to scroll.
- Check the other pickers (sessions, agents, `/queued`, `/timeline`) for the same gap and use one shared filter.

## 3. Tidier chat formatting

Replies sometimes look unstructured. Seen in the owner's screenshot (DeepSeek V4.1 Flash through Nuwacom, 2026-12-02):

- **Inline code chips are heavy.** Every `code` span has a red background with padding, so the spacing comes out as `( go.mod , go.sum , cmd/ )`. Use a lighter style (colour only, or a subtle background without padding) and don't add spaces around it.
- **Raw tool-call text leaks into the chat.** The model wrote `<<<Tool_CALL>>> {"command": …} <<<END_Tool_CALL>>>` as text, and it showed up as a reply. Either recognise this malformed form, or at least render it dimmed as code with a note that the call was not run.
- **A reply was cut off at an unclosed backtick.** The reply ended at "I wrote the block with the wrong tag (`" and lost the rest. The Markdown renderer should treat an unclosed backtick as literal text.
- **Turn layout is uneven.**
  - The `thought 5.4s · 83 tok` footer, `shell …` tool rows and reply text sit at different indents under the orange bar. The footer is sometimes above the tool row and sometimes below the reply.
  - Pick one order for each turn: thinking, tools, reply, then a footer line. Use one indent and keep the space between turns consistent.
- **Spacing.** Keep the blank-line rhythm between a user message and the reply the same everywhere. Lists and paragraphs inside a reply should keep their Markdown spacing.
- Check: golden or snapshot tests of rendered turns that have inline code, lists, a tool row, a leaked tool-call block and an unclosed backtick, at two widths.

## 4. Tool output in the chat, expandable

Today a tool row (`shell  pwd && …`) shows only the call, never what it returned.

- Every tool row (shell, read, grep, edit, MCP and sub-agent results) can expand to show the tool's output. It uses the same cursor, enter and click toggle as the existing collapsible rows (thinking, read-only groups, diffs in `internal/ui/chat.go`).
- Collapsed is the default. The collapsed row adds a short hint, such as `▸ 12 lines` or `exit 1`, and errors are visible without expanding.
- Long output is capped when expanded, with a "+N more lines" tail, the way `thinkMaxLines` caps reasoning. The cap is configurable. ANSI escapes are stripped or rendered safely.
- Config sets the default view, for example `"tui": {"tool_output": "collapsed" | "expanded" | "errors"}`. The value `errors` expands only failed calls. Bad values fall back to `collapsed` with a note, like other tolerant keys. Shown in `/config`.
- Output is display-only and changes nothing in what is sent to the model or stored in the session.
- Check: toggle a row while the tool is still streaming, toggle after reopening a session, and use each config value. Test at narrow width, and make sure toggling doesn't duplicate or lose lines.

## 5. Tool names in prompts follow the tools that are actually sent

Taken from Grok Build (xAI's coding agent), whose prompts name tools by role through a template variable, such as `tools.by_kind.execute`, and drop a sentence when that tool is missing. Today springcode's prompt text names tools directly: `plan.txt` says "edit and write are unavailable", and `edit.txt` refers to "read output". An agent with a restricted tool list, or a renamed tool, still sees those names.

- Add `${TOOL:read}`-style placeholders to the prompt files, replaced with the name the request actually sends. A sentence or line wrapped in a conditional (for example `${IF:shell}…${END}`) is dropped when that tool is absent. Keep the existing `strings.NewReplacer` style, with no template engine.
- Placeholders cover the system prompt, `plan.txt`, the tool descriptions in `prompts/tools/*.txt`, and agent prompts.
- An unknown placeholder fails a test, so it never reaches the model.
- Check: render the system prompt and tool texts for the full tool set, for an agent without shell, and in plan mode. Nothing names a tool that isn't sent.

## 6. Instruction files can't forge harness framing

Taken from Grok Build, which escapes `<system-reminder>` and `<rules>` tags inside AGENTS.md before injecting the file. springcode puts instruction files in the system prompt as `Instructions from: <path>` followed by the text (`instructions.Render`). It also uses its own tags elsewhere, such as `<conversation-checkpoint>` and `<summary>` in compaction. A fetched or repository instruction file could therefore imitate those tags, or add a fake `Instructions from:` header to pass text off as a different, more trusted file.

- In `instructions.Render`, escape the opening `<` of harness tags in file content (case-insensitive, allowing spaces inside the tag). Escape a line that begins with `Instructions from:` the same way.
- Keep the list of harness tags in one place, shared with the code that writes those tags, so a new tag is covered automatically.
- Content is otherwise unchanged. Ordinary HTML or XML in the file (for example `<div>`) passes through as is.
- Check: a file containing `<conversation-checkpoint>`, `</summary>`, `< SUMMARY >` and a forged `Instructions from: ~/.claude/CLAUDE.md` line renders escaped. A file with ordinary markup renders byte for byte. The context breakdown's System row still measures the text actually sent.

## 7. Stall check at turn end (opt-in)

Taken from Grok Build's "laziness classifier". After a turn ends without tool calls, a separate short model call reads the end of the transcript and returns JSON: is the agent stalled or not? Stalled means one of:
- it described an action without making the tool call
- it asked permission for an obvious next step
- it stopped while work clearly remained
- it claimed success that no tool output supports

This matters most for weaker or cheaper models (see the DeepSeek-through-Nuwacom session in item 3).

- After a turn that ends with text only, send the last few messages, with tool calls and results trimmed, to a classifier prompt in `prompts/stall.txt`. The classifier is told it is not the agent and must reply with one JSON object, `{"stalled": bool, "reason": "…"}`.
- If the turn is judged stalled, add a short system note giving the reason and asking the agent to continue, then run one more turn. At most N extra turns per user prompt (default 1). Never when the user interrupted the turn, in plan mode, or while waiting on a question to the user.
- Config: `"stall_check": {"enabled": false, "model": "<provider/model>", "max_retries": 1}`. Off by default. The model defaults to the session model. A bad value falls back to off with a note, like other tolerant keys. Shown in `/config`.
- Show the check in the chat as a dimmed row (`stall check: continued — <reason>`), and count its tokens in usage.
- Malformed classifier output, a timeout, or a provider error means "not stalled". The turn ends normally, with a note in the log.
- Check: fixtures for each kind of stall and each kind of genuine stop (finished, waiting on the user, waiting on a background task). Confirm the extra-turn cap holds, and that an interrupted turn never triggers the check.

## Considered and left out: instructions in the first user message

Grok Build puts rules and AGENTS.md text in a `<rules>` block at the start of the first user message, because that matches how its models were trained. springcode keeps instructions in the system prompt, which suits prompt caching and the context breakdown's System row, and no provider here needs the other layout. Not worth moving without a model-specific reason.
