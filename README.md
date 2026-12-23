# springcode

A terminal coding agent. I borrowed everything from opencode and some thing from crush i liked. that's all.

Why springcode over [opencode](https://github.com/sst/opencode) and [crush](https://github.com/charmbracelet/crush):

- Zero bloat: a system prompt of under 1 KB and 8 tools (about 6 KB), against opencode's 16 KB prompt and 12 tools. No built-in sub-agents, skill lists or Code Mode: `subagent`, `skill` and `question` are only sent once you set them up and they can be used.
- One Go binary, no runtime to install; reads your opencode config, agents and skills as they are.
- The sidebar shows where your tokens go: system prompt, tools, instructions and chat.
- `/undo` and `/redo` take back the agent's file changes along with the message.
- Compaction and retries tuned so small local models (LM Studio, Ollama) keep working.

![springcode fixing a failing test](docs/demo.gif)

## One-line install

```sh
curl -fsSL https://raw.githubusercontent.com/fewmysteriessolved/springcode/main/install.sh | bash
```

macOS and Linux. Installs `spring` to `~/.local/bin`; run it again, or
type `/update` in springcode, to update.

## Manual install

Download the archive for your system from the [latest release](https://github.com/fewmysteriessolved/springcode/releases/latest): `spring_darwin_arm64` (Apple silicon), `spring_darwin_amd64` (Intel Mac), `spring_linux_amd64` or `spring_linux_arm64`. Then check it, unpack it and put `spring` on your PATH:

```sh
curl -fsSLO https://github.com/fewmysteriessolved/springcode/releases/latest/download/spring_darwin_arm64.tar.gz
curl -fsSLO https://github.com/fewmysteriessolved/springcode/releases/latest/download/checksums.txt
shasum -a 256 --ignore-missing -c checksums.txt
tar -xzf spring_darwin_arm64.tar.gz
mkdir -p ~/.local/bin && mv spring ~/.local/bin/
spring --version
```

Or build from source with Go (the version in `go.mod` or newer):

```sh
git clone https://github.com/fewmysteriessolved/springcode.git
cd springcode
go build -o ~/.local/bin/spring ./cmd/spring
```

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
spring -m p/model#high  # …with reasoning effort high (sent as reasoning_effort)
spring --manual      # ask before edits and commands (this run)
spring --auto        # don't ask (this run; the default)
spring --print "…"   # one answer, no UI
```

`esc` stops a turn. `tab` switches BUILD / PLAN mode. `shift+tab` switches
auto / manual. `ctrl+c` twice quits.

Drag with the mouse to select text in the chat or the input; releasing copies
it. In the input, `shift` with the arrow keys, `home` or `end` selects too:
typing replaces the selection, `backspace` deletes it, `ctrl+c` copies it.

| Command | |
| --- | --- |
| `/model` | pick a model (`ctrl+o`) |
| `/effort` | reasoning effort for this session: `low`, `medium`, `high` or `off` |
| `/sessions` | open a saved session (`ctrl+s`) |
| `/new` | new session |
| `/plan`, `/build` | read-only or full mode |
| `/auto`, `/manual` | don't ask, or ask before edits and commands |
| `/permissions` | saved "always" answers; remove them |
| `/mcp` | manage MCP servers |
| `/shells` | background shell jobs: list, stop |
| `/skills` | turn skills on or off |
| `/themes`, `/theme` | switch colour theme (spring, meta, crush) with live preview |
| `/config` | settings |
| `/copy` | copy the last answer |
| `/stats`, `/usage` | usage statistics: tokens per model |
| `/compact` | summarize the conversation to free context |
| `/undo`, `/redo` | take back the last message and its file changes, or bring it back |
| `/expand`, `/collapse` | open or close folded rows |
| `/update` | check for a newer release and install it |
| `/help` | all keys and commands |
| `/exit` | quit |

`ctrl+p` opens all commands as a menu.

Colours: `"theme": "spring"`, `"meta"` or `"crush"` in `springcode.jsonc` (default
`spring`); `/themes` switches live.

At start springcode asks GitHub whether there is a newer release and, if so,
says so in a line above the input. Turn that off in `/config` or with
`"updateCheck": false` in `springcode.jsonc`.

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

## Credits

Prompts and tool descriptions adapted from opencode (MIT, see
`prompts/CREDITS.md`). Built with Bubble Tea, Lip Gloss, Bubbles and Glamour.
