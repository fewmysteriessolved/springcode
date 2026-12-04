# springcode

A terminal coding agent. You type a task, and the model reads your code, edits
files and runs commands, running on its own or asking first, as you choose. The
sidebar shows how many tokens the system prompt, the tools and the chat use. A
Go rewrite of [opencode](https://github.com/sst/opencode) with a [Charm](https://charm.land)
interface. It reads opencode's config files too.

![springcode fixing a failing test](docs/demo.gif)

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/fewmysteriessolved/springcode/main/install.sh | bash
```

macOS and Linux. Installs `spring` to `~/.local/bin`; run it again to update.

## Configure a model

Already use opencode? Skip this. Otherwise create
`~/.config/springcode/springcode.jsonc`. Any OpenAI-compatible server works
(LM Studio, Ollama, OpenRouter, Groq):

```jsonc
{
  "model": "openrouter/qwen/qwen3-coder",
  "provider": {
    "openrouter": {
      "npm": "@ai-sdk/openai-compatible",
      "options": {
        "baseURL": "https://openrouter.ai/api/v1",
        "apiKey": "{env:OPENROUTER_API_KEY}"
      },
      "models": { "qwen/qwen3-coder": { "limit": { "context": 262144 } } }
    }
  }
}
```

`{env:NAME}` reads an environment variable. For a local server, set `baseURL`
to e.g. `http://localhost:1234/v1`.

## Use

```sh
cd my-project
spring               # start
spring -c            # continue the last session here
spring -m p/model    # use another model for this run
spring --manual      # ask before edits and commands (this run)
spring --auto        # don't ask (this run; the default)
spring --print "…"   # one answer, no UI
```

`esc` stops a turn. `tab` switches BUILD / PLAN mode. `shift+tab` switches
auto / manual. `ctrl+c` twice quits.

| Command | |
| --- | --- |
| `/model` | pick a model (`ctrl+o`) |
| `/sessions` | open a saved session (`ctrl+s`) |
| `/new` | new session |
| `/plan`, `/build` | read-only or full mode |
| `/auto`, `/manual` | don't ask, or ask before edits and commands |
| `/permissions` | saved "always" answers; remove them |
| `/mcp` | manage MCP servers |
| `/shells` | background shell jobs: list, stop |
| `/skills` | turn skills on or off |
| `/config` | settings |
| `/copy` | copy the last answer |
| `/stats`, `/usage` | usage statistics: tokens per model |
| `/compact` | summarize the conversation to free context |
| `/undo`, `/redo` | take back the last message and its file changes, or bring it back |
| `/expand`, `/collapse` | open or close folded rows |
| `/help` | all keys and commands |
| `/exit` | quit |

`ctrl+p` opens all commands as a menu.

## Instructions

springcode sends your instruction files to the model with every request. The
global one is the first that exists of `~/.config/springcode/AGENTS.md`,
`~/.config/opencode/AGENTS.md` and `~/.claude/CLAUDE.md` (`--config-source`
leaves out the first or the second). The project's are the `AGENTS.md` of
every folder from the working folder up to the project root, nearest first; a
folder without one gives its `CLAUDE.md` instead. The `instructions` list in
the config adds paths, globs and URLs:

```jsonc
"instructions": ["docs/rules.md", "docs/**/*.md", "https://example.com/rules.md"]
```

Relative entries are looked for from the working folder up to the project
root; one that leaves the project is skipped with a note. A URL gets 5 seconds
and no credentials, and a failure is a note. Files are read again at the
start of every turn, URLs once at startup. Each file is sent as
`Instructions from: <path>` and its text, and the sidebar counts them as
`instructions`.

## Long sessions

When the conversation reaches the model's window minus a buffer, springcode
asks the model for a summary, keeps the newest messages word for word and
goes on from there; the chat shows one `compacted` row you can expand, and
the full chat stays in the session file. A session opened again (`-c`)
continues from the summary. `/compact` does it now; during a turn it waits
for the turn to end. With a window springcode doesn't know, it compacts only
when the server says a request is too long.

```jsonc
"compaction": {
  "auto": true,        // false: only /compact and too-long requests
  "buffer": "20%",     // or a token count, e.g. "12000"; default: the larger of 15% and 16k tokens
  "keep": { "tokens": 15000 }  // the newest messages kept word for word
}
```

A buffer is never more than 40% of the window, and what is kept never more
than a quarter of it, so small local models still work. To have another model
write the summaries, add an agent named `compaction` with a `model:` (see
Create an agent); a model LM Studio hasn't loaded isn't used.

A request that fails because of the connection, a 408, a 429, a 5xx or a
stream that breaks off is sent again, up to 10 times, with waits that grow
from 2 to 10 seconds (a `Retry-After` is honoured, up to 15 minutes); timeouts
are retried at most 3 times. A model that can't be reached at all (no network,
name not found) is tried for up to an hour, at most 30 seconds apart. The chat
shows `retrying in 4s (2/10): <reason>` and `esc` stops it. Other 4xx answers
and quota or billing errors are not retried. `--print` doesn't retry once it
has printed text.

## Usage

`/stats` (or `ctrl+p`) shows the tokens used, per model, for today, 7 days,
30 days, this year or all time (left and right change the period). Every
request the server accepts is counted, including sub-agents, summaries and
retried attempts; a stream that breaks off is counted as an estimate (`~`). A
rejected request isn't counted. The log holds times, models, counts and no
prompt text.

## Undo

`/undo` takes back your last message: the files the agent changed during it
go back to how they were, and the message returns to the input. Repeat it to
go further back. `/redo` brings it all back. Typing a new message makes the
undo final. A message and the sub-agent work it started are one step. `/undo`
stops a running turn first and refuses while sub-agents work.

Your own edits are left alone, unless they touch a file the agent changed in
the same step. Not restored: git-ignored files, files outside the project,
what commands did anywhere but in the project's files, and nested
repositories; steps with no snapshot (old sessions) lose only their messages.
Snapshots are kept for 30 days. If an undo or redo stops half way, new
messages wait until `/redo` has brought the files back.

## Tools

The model gets these tools: `read`, `glob`, `grep`, `list`, `shell`, `edit`, `write`, `webfetch`, `question` (in the UI only), `skill` and `subagent` when you have any, and MCP tools. Each is switched in the config or an agent's `tools` map, e.g. `"tools": {"webfetch": false}`.

- `todowrite` keeps a todo list for a long task (shown in the sidebar and in the chat). It is off by default: `"tools": {"todowrite": true}`. A sidebar with its own `sidebar.sections` list must add `"todo"`.
- `question` lets the model ask you to pick from options or type an answer. It is offered in the UI, not in `--print` and not to sub-agents: `"tools": {"question": false}` turns it off.
- `shell` takes `background: true` for a long command: its output goes to a file the model can `read`, and the model is told that it ended at its next request. `/shells` lists the jobs and stops one (enter, then `y`). At most 8 run at once; they end when springcode quits, but jobs keep running across `/new`, and `kill -9` of springcode leaves them running.
- `apply_patch` (several edits and files in one call) is offered instead of `edit` and `write` to `gpt-5` and later models, as in opencode. `"tools": {"apply_patch": true}` gives it to every model, `false` takes it away.
- `lsp`: after `edit`, `write` or `apply_patch` the result lists new errors from a language server. `gopls` is tried for `.go` files when it is on `PATH`; add others with `"lsp": {"name": {"command": ["pyright-langserver", "--stdio"], "extensions": [".py"]}}`, remove one with `"disabled": true`, turn all off with `"lsp": false`. `/config` shows each server. A project-level `lsp.<name>.command` starts that program on the first edit of a matching file without a prompt (as project MCP servers do). The first edit of a `.go` file can wait up to about 13 s while gopls starts.
- `stall_check` (off): `"stall_check": {"enabled": true, "model": "provider/model", "max_retries": 1}`. After a turn that ends in text with no tool call, a short extra request asks whether the agent stalled (described an action without doing it, asked permission for an obvious step, stopped early or claimed unproven success). If so it is told to continue, at most `max_retries` (0 to 3) times per prompt. It costs one more request per turn.

How tool calls show in the chat: `"tui": {"tool_output": "collapsed", "tool_output_lines": 200}`. `tool_output` is `collapsed` (a row shows a short hint such as `▸ 12 lines`; click or enter opens it), `expanded` or `errors` (only failed calls open); `tool_output_lines` (at least 10) caps an open row.

Select text in the chat by dragging with the mouse; on release it is copied to the clipboard (OSC 52) as displayed, without the borders and sidebar. A click without a drag opens or closes a row; the wheel still scrolls. In the pickers (`ctrl+o`, `/sessions`, `/timeline`, `/shells`) typing filters the list, `esc` clears the filter and then closes.

## Auto and manual

Auto is the default. Manual asks before edits, commands, MCP tools and folders
outside the project.

| | auto | manual |
| --- | --- | --- |
| read, glob, grep, list, skill, subagent | allow | allow |
| read `.env`, `.env.*` (not `.env.example`) | ask | ask |
| edit, write, shell, webfetch, MCP tools | allow | ask |
| folders outside the project | allow | ask |
| your `deny` rule | denied | denied |
| your `ask` rule | asks | asks |
| your `allow` rule | allowed | allowed |

`webfetch` (fetch a URL as markdown, text or HTML; 5 MiB, 30 s by default) asks
per URL; "always" saves the site (`https://host` and `https://host/*`). A
redirect to a site a `deny` rule matches is not followed. Turn it off with
`"tools": {"webfetch": false}`.

Switch with `shift+tab`, `/auto` or `/manual`; `--manual` and `--auto` set it
for one run, and `"approval": "auto"` or `"manual"` in `springcode.jsonc` sets
the default. It applies from the next tool call. PLAN mode still asks before
shell and MCP tools, in auto too. `--print` can't ask: in auto it runs edits and
commands unattended, in manual it refuses them.

When asked, answer `y` (yes), `a` (always) or `n` (no). For a shell command,
`a` saves its prefix (such as `git commit *`) for this project, across
restarts; the prompt shows what will be saved (not offered for commands that
set variables, write to a file, or can't be analysed). Other answers last for
the session. `/permissions` lists and removes saved ones. An "always" only settles
an ask; it never overrides a `deny`.

## Rules

Rules go in `opencode.jsonc` or `springcode.jsonc`, in the `permission` form
of opencode or its `permissions` list. The last matching rule wins:

```jsonc
"permission": {
  "bash": { "*": "ask", "git *": "allow", "rm *": "deny" },
  "read": { "*.pem": "deny" }
}
```

- A malformed rule stops startup (exit 2) and names the file and key.
- When you have a `shell` or `external_directory` deny rule, a command
  springcode can't analyse (for example `eval`, `source`, `... | sh`, or a
  variable as the command name) is refused, and the model is told to rewrite it.
  A `"*": "deny"` counts too, because it denies `external_directory` as well:
  `{"*": "deny", "bash": "allow"}` refuses such a command, unless
  `external_directory` is allowed again after it.
- A `/config` row decided by a project file, an agent or a locked rule shows
  `(set by <file>)` and can't be changed there; change it in that file. A row
  you switch to deny does not cancel a more specific `allow` (`"git *": "allow"`)
  in a project file, or, after a restart, in `springcode.jsonc` itself. If the
  global `opencode.jsonc` has such a pattern, the row becomes locked after the
  switch.
- Config files are also found in parent folders, and `{file:path}` works where
  `{env:NAME}` does.

### What a project can change

A project's config files win over your global ones, so a project you open can
set rules, start MCP servers, point providers somewhere else and read files
through `{file:path}`. Open only projects you trust. Approval is the exception:
a project's `springcode.json` can set `"manual"`, but its `"auto"` is ignored
when your global file says manual (with a note).

### Upgrading from v0.1.0

- Instruction files (`AGENTS.md`, `CLAUDE.md`, `instructions`) are now sent to the model.
- Token usage is recorded from this version on (no prompt text); older sessions have none.
- Edits, shell commands and MCP tools run without asking by default, and `--print` runs them.
- Patterned and list rules that were ignored are now enforced.
- Reading `.env` files asks (`--print` refuses).
- An unset `{env:}` or an unreadable `{file:}` in a rule stops startup.
- `write` is governed by `edit`.
- Manual mode asks for folders outside the project.
- Session answers end at `/new`.
- `a` on a shell command saves its prefix.
- Agents of the same name merge; nested files and `mode` folders are agents.
- `temperature` is sent; `agents.build` and `agents.plan` apply.
- Other bad values are skipped with notes.
- Commands that can't be analysed are refused when a deny rule needs them checked.

Rules guard against mistakes; they are not a sandbox. Limits to know: `grep`
over a folder can print lines from a denied file inside it; a `read` or
`edit` rule doesn't stop a shell command (`cat`, `>`) from reading or writing
the file; and paths are
compared as written, so a symlink to a denied file is not denied.

## Create an agent

An agent is a model with its own instructions, e.g. a small model for easy jobs.
Add a file to `~/.config/springcode/agents/` (or `<project>/.opencode/agents/`);
the file name is the agent's name.

`~/.config/springcode/agents/muse.md`:

```markdown
---
description: "Quick, easy tasks: renames, small edits, simple questions"
mode: subagent
model: openrouter/qwen/qwen3-coder
tools:
  shell: false
---
Do the task you are given, briefly. Finish with a short report of what you did.
```

Run it with `@muse <task>`, or let the main model hand it work (it picks
agents by `description`). With `mode: primary`, `tab` switches the main chat to
it.

Definitions of one agent in several files are merged, later files winning;
their rules add up: an earlier `deny` stays unless a later file has a matching
`allow`. `agents.build`
and `agents.plan` in the config set the model, prompt and rules of BUILD and
PLAN (PLAN's own limits stay on top). `disabled: true` removes an agent (not build or plan).

## Create a skill

A skill is instructions the model loads only when it needs them. Add a folder
with a `SKILL.md` to `~/.config/springcode/skills/` (or `<project>/.springcode/skills/`):

`~/.config/springcode/skills/release-notes/SKILL.md`:

```markdown
---
name: release-notes
description: Write release notes from the git log
---
1. Run `git log --oneline <last-tag>..HEAD`.
2. Group the changes under Added, Fixed and Changed.
```

`name` and `description` are required. `/skills` turns skills on or off.

## Credits

Prompts and tool descriptions adapted from opencode (MIT, see
`prompts/CREDITS.md`). Built with Bubble Tea, Lip Gloss, Bubbles and Glamour.
