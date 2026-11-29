# springcode: design

**Date:** 2026-11-29
**Command:** `spring`
**Repo:** `~/Documents/visual_code/springcode`

## Intent

springcode is a terminal coding agent written in Go. It works like opencode v2 does today, but has a Charm-style UI (Bubble Tea / Lip Gloss), a few features the owner misses in opencode, and full ownership of the code.

Why:

- **Own the whole thing.** opencode is open source, and the owner wants to keep its features and config. But they want to change its style and menus freely, and add things to the sidebar or bottom bar whenever they like. "Full control" means changing the code, not configuring a plugin system.
- **Find out how a Go agent compares with TypeScript opencode** on speed and resource use.
- **No context overhead.** The owner runs local models on a remote LM Studio server (lmonster). With Grok build, the context was full after 2–3 prompts, while opencode works well. springcode must stay at least as lean as opencode, and must show where every token goes.


## Goals

1. Everyday coding sessions against lmonster models, matching opencode v2 features (list below).
2. **Layout A:** chat on the left, a fixed sidebar on the right with these sections:
   - **Model:** name and provider.
   - **Context:** `used / window` tokens, a percentage bar, and a breakdown into **system / tools / chat**. Tools are split further into built-in vs per-MCP-server.
   - **Modified files:** one row per file the session changed, showing `+added -removed` lines. Counts only. The diffs themselves appear inline in the chat, like opencode.
   - **Sub-agents:** running and finished, each with its model, state and tokens used.
   - **MCP:** each server's on/off state and the tokens its tool definitions cost.
3. **Bottom status bar:** mode (BUILD/PLAN), model, `ctx NN%`, modified-file totals, agent count, MCP count. It can be hidden with a config setting.
4. **Sub-agents with different models**, using the owner's existing opencode agent files:
   - Typing `@muse <prompt>` hands that prompt to the muse agent, which runs on muse-glimmer, while the main conversation stays on qwen. Typing `@` opens a picker of agents.
   - The main model can also hand work to a sub-agent itself (opencode's `task` tool), choosing by each agent's `description`.
   - Sub-agents run **in the background by default**, several at once, as in opencode 2.3. The parent session stays usable while they run.
   - A sub-agent starts with a fresh context. Only its final report enters the parent conversation. In the chat it shows as one collapsed row (`◆ muse · 4 calls · 3.1k tok · done`) that can be expanded to show its transcript.
5. **Multiple providers** with a model picker: lmonster (LM Studio), OpenRouter, and anything else opencode's config can describe.
6. **MCP servers** from config, which can be switched on and off during a session from a menu.
7. **Easy to extend in code.** Sidebar sections and status-bar items are small components that all share one interface. Adding one means writing one Go file and registering it with one line. Config only picks which components are shown and in what order.
8. **Every token is visible.** The system prompt and every tool description are plain text files in the repo, embedded into the binary, so the owner can read and edit anything sent to the model.

### opencode v2 parity (what "like opencode today" means)

To be built across the phases below:

- Build and plan modes (primary agents), switched with Tab.
- Approval prompts per tool (ask / allow / deny), following opencode's `permission` config.
- Saved sessions that can be resumed and listed.
- Tools: read, write, edit, multi-edit or patch, bash (including async/background shell commands, as in opencode 2.0), grep, glob, list, webfetch, todo, and task (sub-agent).
- Context compaction when the window fills up.
- Undo/revert of file changes made by the agent.
- Custom slash commands, from opencode-style command files.
- `AGENTS.md` project instructions.
- Themes and configurable keybinds.
- LSP diagnostics fed back to the model.
- Code Mode: the agent writes a short script that calls MCP tools, instead of making one tool call at a time.

## Non-goals

- The web and desktop clients, and opencode 2.0's shared background service. springcode is one terminal binary, with no server process.
- A runtime plugin system. Extending it means changing the code.
- Sharing sessions to the cloud.
- Supporting opencode's TypeScript plugins.

## Anti-goals (failure even if it works)

- **Context bloat.** If a fresh session sends noticeably more tokens than opencode for the same setup, it has failed. The system prompt plus built-in tool definitions should be about as large as opencode's or smaller, and the number must be visible in the context breakdown.
- **Hidden tokens.** Nothing may be sent to the model that doesn't show up in the breakdown.
- **Heavy runtime.** Slow startup, high idle memory, or a background daemon.
- **A config system so large that the code becomes hard to change.**

## Constraints

- **Language: Go.** UI built with Charm libraries (Bubble Tea, Lip Gloss, Bubbles, Glamour for markdown). These are MIT-licensed. Don't copy code from Crush (Charm's agent), because its licence is not open source. The archived Go version of opencode (`opencode-ai/opencode`, MIT) may be read for ideas.
- **Reads the owner's existing opencode config unchanged:**
  - `~/.config/opencode/opencode.jsonc` (and project `opencode.json`). The owner's file uses a `providers` map with `settings.baseURL`, `settings.apiKey: "{env:LMONSTER_API_KEY}"`, `env`, `package`, and `models: { name: { modelID } }`. opencode also has an older `provider` / `options` shape. Both must parse.
  - The `mcp` block, including `disabled`. The project-level `opencode.json` uses `mcp.servers.<name>` with `type: "local"`, `command[]` and `cwd`.
  - `~/.config/opencode/agents/*.md`: YAML front matter (`description`, `mode`, `model` as `provider/model`) followed by a markdown prompt body. The owner has `muse.md` (lmonster/muse-glimmer, easy tasks) and `qwen.md` (lmonster/unsloth-qwen3.8-27b, complex tasks), both `mode: all`.
  - The default model comes from the top-level `model` key.
- **Settings that only springcode has** (which sidebar sections are shown and in what order, hiding the bottom bar) go in `~/.config/springcode/springcode.jsonc`. *Builder's call, approved as a default.*
- macOS is the main platform (the owner's login shell is fish). Linux should work.
- The LM Studio server sits behind a Cloudflare tunnel and can return HTTP 530 when it's offline. Show that as one clear line.

## Approaches considered

| | Approach | Trade-off |
|---|---|---|
| A | Go Bubble Tea TUI as a client of `opencode serve` (the agent stays TypeScript) | Fastest way to the new look, with full compatibility. But it teaches nothing about Go running the agent, and keeps opencode's overhead. |
| **B** | **Full Go rewrite: agent loop, tools, providers, sessions, UI** | **Chosen.** It is the only option that answers the Go vs TypeScript question and gives full control over every token. The cost is rebuilding features opencode already has. |
| C | Fork the archived Go opencode | A working start, but the code is about a year behind and the design is someone else's. Useful only for reading ideas. |

## Decided by the owner

- Approach B, in Go.
- Layout A (fixed right sidebar) plus the bottom bar from layout C, which can be hidden in config.
- The context breakdown into system / tools / chat.
- Diffs inline in the chat, and only +/− counts in the sidebar.
- `@agent` hand-off to a different model, with the main conversation keeping its own model.
- Multiple providers, including OpenRouter. MCP servers.
- Everything else behaves like opencode v2 today.
- Name `springcode`, command `spring`.

- **Model loading on lmonster (owner approved the proposal):**
  - springcode **never unloads** a model, because unloading affects everyone using the server.
  - When an agent needs a model that isn't loaded, springcode asks before loading it, through LM Studio's REST API (`POST /api/v1/models/load`). The load keeps already-loaded models ("add" mode).
  - Until the model is ready, that agent's requests wait in a per-model queue, and the sidebar shows `waiting for model`.
  - When models are already loaded, sub-agents on different models run truly in parallel.
  - On non-LM-Studio providers (OpenRouter and others) there is no loading step.

## Calls made during design (owner may correct)

- **Provider protocol:** v1 uses the OpenAI-compatible chat-completions API with streaming and tool calls. That one protocol covers LM Studio, OpenRouter, Ollama and Groq. Native Anthropic and Gemini clients come later, behind the same provider interface.
- **Sub-agent context:** each sub-agent starts fresh, and only its final report returns to the parent.
- **Counting tokens:** the total "used" figure comes from the `usage` the server reports on each response. The system / tools / chat split is estimated locally with a tokenizer approximation, then scaled so it adds up to the server's total. The context window size comes from the model's config `limit.context` if set, otherwise from LM Studio's `/api/v1/models` (loaded context length). If neither is available, show a percentage of "unknown" rather than guessing.
- **Narrow terminals:** the sidebar hides itself below a width threshold (about 100 columns). The bottom bar stays.
- **Colours:** springcode's own warm palette (see `internal/ui/palette`).
- **Modified files and undo follow opencode:** changes are tracked by taking a snapshot of the working tree (a separate git object store, so it also works in directories that aren't git repos). Files changed by bash commands count too, not only edits from the write/edit tools. Phase 1 builds the snapshot layer, because phase 4's undo/revert sits on top of it.
- **Themes and keybinds:** springcode ships its own charm.land-style themes and does not try to render opencode theme JSON. opencode's `keybinds` setting is honoured wherever an action exists in both apps. Theme and keybind settings that only springcode has go in `springcode.jsonc`.
- **Code Mode runtime:** an embedded pure-Go JavaScript engine (goja), so scripts look like opencode's and nothing extra needs installing. It is built only in phase 4, and its effect on binary size and startup is measured in phase 5. If it breaks the "heavy runtime" anti-goal, Code Mode becomes optional at build time. The tokens of every generated script count in the chat part of the context breakdown.
- **Provider packages:** the owner's config only uses `@opencode/ai/providers/openai-compatible`, so v1's single protocol covers it. A provider whose `package` names some other protocol is listed but greyed out, with a "not supported yet" note, and doesn't crash the app.
- **Remote MCP:** API-key and header auth in phase 3. OAuth follows opencode's flow but only gets built if a server actually needs it. The owner's only MCP server today, hexstrike-ai, is local and disabled.

## Phases

Each phase can be used on its own. The design covers all of them; planning starts with phase 1.

1. **Core:** config loading (providers, models, default model), OpenAI-compatible streaming client, agent loop, tools (read, write, edit, bash, grep, glob, list), approval prompts, saved sessions, layout A with the context breakdown, the modified-files list, the bottom bar, inline diffs, and the model picker.
2. **Agents:** loading `agents/*.md`, `@agent` hand-off and its picker, the `task` tool, background parallel sub-agents, the sidebar sub-agent section, and build/plan modes.
3. **MCP:** stdio (`type: local`) and remote servers, switching them on and off during a session, and per-server token cost.
4. **Parity:** compaction, undo, custom commands, `AGENTS.md`, webfetch, todo, async bash, themes and keybinds, LSP, and Code Mode.
5. **Comparison:** a repeatable benchmark against opencode on the same model and task, measuring cold start time, idle and peak memory, binary size, tokens in the first request, and total tokens per task. Results go in the repo.

## Left to the builder

- Package layout, and how the agent loop and UI communicate. It must stay responsive while several sub-agents stream.
- Session storage format (for example SQLite through a pure-Go driver, or JSONL files).
- How diffs are computed, and how syntax highlighting is done.
- Which tokenizer approximation to use.
- Test strategy. Use a mock OpenAI-compatible server.
- Exact keybinds, except Tab for switching modes, as in opencode.

## Addendum (2026-11-29): commands, menu, modes (owner approved)

- **Slash commands:** typing `/` at the start of the input opens a filtered list above it. Tab or enter completes and runs the selected command, and esc closes the list. The commands are:
  - `/model` (alias `/models`)
  - `/sessions`
  - `/new`
  - `/plan`
  - `/build`
  - `/sidebar`
  - `/statusbar`
  - `/copy` (copies the last answer)
  - `/help`
  - `/exit` (alias `/quit`)
  - `/compact` and `/undo` arrive in phase 4.
- **Command menu:** ctrl+p opens the same commands as a centred, filterable menu that shows key hints. Terminals never receive cmd, so ctrl+p is the key.
- **Modes:** Tab toggles BUILD ↔ PLAN, except while the `/` list is open.
  - PLAN does not send `edit` or `write` to the model at all.
  - In PLAN, `shell` always asks.
  - PLAN appends one line from `prompts/plan.txt` to the system prompt, and that line is counted in the breakdown.
  - The mode pill shows `PLAN` in sienna or `BUILD` in orange.
- **Why:** this gives parity with opencode's command and mode flow, and removing tools in PLAN saves tokens.
- **Alternative rejected:** keeping `edit`/`write` visible in PLAN and denying them only at call time. Rejected because it wastes tokens and invites failed calls.

## Addendum (2026-11-29): tidy chat (owner approved)

**Problem:** long agent runs fill the chat with one row per read/grep and one `thought …` line per request. The reasoning text can't be seen at all.

**Collapsible thinking:** each model request's `thought …` footer becomes a collapsible row, `▸ thought 1m53s · 4.8k tok · 42.7 tok/s`.
- Expanding it shows that request's reasoning text, dim and indented.
- The reasoning is kept in UI memory only. It is never written to the session and never sent to the model.
- Durations of 60s or more are shown as `1m53s`. Token counts of 1000 or more use `tokens.Fmt`.

**Tool grouping:** consecutive read-only tool calls (`read`, `list`, `glob`, `grep`, plus MCP tools) collapse into one row, `▸ read 4 · grep 1 · util.go, save.go, …`.
- They count as consecutive when no assistant text and no `edit`/`write`/`shell` call comes between them.
- `edit`, `write` and `shell` keep their own rows and their diffs.
- Paths in tool titles are shown relative to the project directory.
- There is one blank line between rows.

**Navigation:**
- alt+↑ and alt+↓ move a `›` cursor over the collapsible rows.
- enter or space toggles the row under the cursor.
- `/expand` opens every row and `/collapse` closes every row.

**Alternatives rejected:**
- Hiding tool rows entirely, because you lose oversight.
- Grouping edits too, because changes must stay visible.
