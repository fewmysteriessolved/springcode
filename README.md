# springcode

```
╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱
 code
█▀▀▀ █▀▀█ █▀▀█ ▀█▀ █▄ █ █▀▀▀
▀▀▀█ █▀▀▀ █▀█▀  █  █ ▀█ █ ▀█
▀▀▀▀ ▀    ▀  ▀ ▀▀▀ ▀  ▀ ▀▀▀▀
╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱
```

springcode is a terminal coding agent. You type a task, and the model reads your
code, edits files and runs commands, asking you before it changes anything. The
command is `spring`.

![springcode fixing a failing test](docs/demo.gif)

springcode is a Go rewrite of [opencode](https://github.com/sst/opencode) (MIT),
with a [Charm](https://charm.land) (Bubble Tea) interface. It is built to waste
none of your model's context. The sidebar shows exactly how many tokens the
system prompt, the tools and the chat use, so nothing is hidden. It reads
opencode's config files, so an existing opencode setup works unchanged.

---

## Contents

- [Requirements](#requirements)
- [Install](#install)
- [Quick start](#quick-start)
- [The screen](#the-screen)
- [Working with the agent](#working-with-the-agent)
- [Commands](#commands)
- [Modes](#modes)
- [Keys](#keys)
- [Command line](#command-line)
- [Configuration](#configuration)
- [Agents](#agents)
- [Skills](#skills)
- [Customising the sidebar](#customising-the-sidebar)
- [Troubleshooting](#troubleshooting)
- [What's next](#whats-next)
- [Credits](#credits)

---

## Requirements

- **Go 1.27+**, only if you build it from source (`brew install go`).
- **git** on your `PATH`, for the "Modified files" list. springcode still works
  without it, but it can't show which files changed.
- A model server with an **OpenAI-compatible API**, for example LM Studio,
  OpenRouter, Ollama or Groq.
- macOS or Linux.

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/fewmysteriessolved/springcode/main/install.sh | bash
```

This downloads the prebuilt `spring` for your Mac or Linux machine (arm64 or
amd64), checks its SHA-256 and puts it in `~/.local/bin`. Run the same line
again to update. To pick a release or folder:
`… | bash -s -- --version v0.1.0 --dir /usr/local/bin`.

### From source

```sh
git clone https://github.com/fewmysteriessolved/springcode.git ~/Documents/visual_code/springcode
cd ~/Documents/visual_code/springcode
go build -o spring ./cmd/spring
mkdir -p ~/.local/bin && ln -sf "$PWD/spring" ~/.local/bin/spring
```

Make sure `~/.local/bin` is on your `PATH`. To update, run `git pull` and the
same `go build` line again.

## Quick start

### 1. Tell springcode about your model

If you already use opencode, **skip this step**, because springcode reads
`~/.config/opencode/opencode.jsonc`. If you don't use opencode, create
`~/.config/springcode/springcode.jsonc`.

**LM Studio server** (for example the lmonster server):

```jsonc
{
  "model": "lmonster/qwen3.8-27b",
  "providers": {
    "lmonster": {
      "name": "LMonster (LM Studio)",
      "package": "@opencode/ai/providers/openai-compatible",
      "settings": {
        "baseURL": "https://lmonster.iawiki.org/v1",
        "apiKey": "{env:LMONSTER_API_KEY}"
      },
      "models": {
        "qwen3.8-27b":  { "modelID": "qwen/qwen3.8-27b" },
        "muse-glimmer": { "modelID": "meta/muse-glimmer" }
      }
    }
  }
}
```

**OpenRouter:**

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
      "models": { "qwen/qwen3-coder": {} }
    }
  }
}
```

`{env:NAME}` is replaced with that environment variable, so API keys stay out of
the file. Set the key in your shell, for example `set -gx LMONSTER_API_KEY sk-…`
in fish or `export LMONSTER_API_KEY=sk-…` in zsh.

### 2. Start it in your project

```sh
cd ~/my-project
spring
```

### 3. Give it a task

Type what you want and press **enter**:

```
› the tests in api_test.go fail since the last change, find out why and fix it
```

The agent reads files, searches the code and proposes changes. Before it writes
a file or runs a command, an approval box appears above the input showing
exactly what will happen:

```
╭───────────────────────────────────────────╮
│ Allow edit: tui/api.go?                    │
│ @@ -40,6 +40,9 @@                          │
│ - return fetch(url)                        │
│ + return withRetry(func() error { … })     │
│ [y] yes  [a] always this session  [n] no   │
╰───────────────────────────────────────────╯
```

Press **y** to allow it once, **a** to allow that kind of action for the rest of
the session, or **n** to refuse. When you refuse, the model is told and
continues another way.

## The screen

```
┌─ chat ─────────────────────────────────────┬─ sidebar ───────────────────┐
│ › add retry with backoff to the API client │ ╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱ │
│                                            │  code   S P R I N G         │
│   read  tui/api.go                         │ ╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱ │
│   edit  tui/api.go +24 -3                  │ add retry with backoff      │
│   @@ -40,6 +40,27 @@                       │ ~/…/myapp                   │
│   + func withRetry(...) {                  │                             │
│   shell go test ./...                      │                             │
│                                            │ Model ──────────────────────│
│ Added withRetry() with backoff.            │ qwen3.8-27b                 │
│ The tests pass.                            │ LMonster (LM Studio)        │
│                                            │                             │
│                                            │                             │
│                                            │ Context ────────────────────│
│                                            │ 18.4k / 32.8k           56% │
│                                            │ ███████████████░░░░░░░░░░░░ │
│                                            │ system                 1.1k │
│                                            │ tools                  3.5k │
│                                            │   builtin              2.3k │
│                                            │   github               1.2k │
│                                            │ chat                  15.0k │
│                                            │                             │
│                                            │                             │
│                                            │ Modified files ─────────────│
│                                            │ tui/api.go           +24 -3 │
│ ╭────────────────────────────────────────╮ │                             │
│ │ › Type a message…                      │ │                             │
│ ╰────────────────────────────────────────╯ │ MCPs ───────────────────────│
│                                            │ ● github     running · 1.2k │
├────────────────────────────────────────────┴─────────────────────────────┤
│ BUILD │ qwen3.8-27b │ ctx 56% │ 1 files +24 -3 │ agents 0 │ mcp 1/1      │
└──────────────────────────────────────────────────────────────────────────┘
```

- **Chat (left):**
  - Your messages and the model's answers.
  - Tool rows sit directly under the message they belong to. Paths are shown
    relative to the project.
  - Read-only steps that follow each other (`read`, `list`, `glob`, `grep` and
    MCP tools) fold into **one row**, e.g. `▸ read 4 · grep 1 · util.go, save.go, …`.
    Steps where the model only thought and called tools join the same row.
  - `edit`, `write` and `shell` always get their own row. Edits show their
    diff right in the chat. Long diffs are folded, and **enter** on an empty
    input expands them.
  - Rows marked **▸** can be opened: select one with **alt+↑ / alt+↓** and press
    **enter** or **space**; **esc** clears the selection. `/expand` opens all
    of them, `/collapse` closes them again.
- **Sidebar (right):**
  - **Logo and session:** the session title (your first message) and the
    project folder.
  - **Model:** the model in use and its provider. After the first reply, a dim
    line such as `last: 3.2s · 41.3 tok/s` shows the last request's thinking
    time and speed.
  - **Context:** how much of the model's context window is used, as a
    percentage. The breakdown into **system** (springcode's instructions),
    **tools** (the tool definitions sent with every request) and **chat** (the
    conversation so far) shows where the space goes. The numbers are estimated
    when you start and become the server's real count after each reply. If the
    window size is unknown, it shows `18.4k / ?`. While an MCP server is
    running, **tools** is split into indented rows: `builtin` first, then one
    row per running server, so you can see what each server costs.
  - **Modified files:** every file changed in this session, with lines added and
    removed. It includes changes made by shell commands, not only by the edit
    tool.
  - **MCPs:** your configured MCP servers and their state. A teal `●` means
    running (with the tokens its tool definitions cost), a honey `◐` means
    still starting, a dim `○` means off (including servers disabled in your
    config), and a red `✗` with the reason below it means it failed.
- **Bottom bar:** a one-line summary that is always visible, even when the
  sidebar is hidden. While the model streams, the `tok/s` item after `ctx`
  shows its live speed (estimated from the text so far); when idle it shows
  the last reply's speed.

**Thinking time and speed.** While the model works before it shows anything,
the chat shows `thinking… 4s`. Models that stream their reasoning (qwen3,
deepseek) keep this row up until the answer or a tool call starts; the
reasoning text is kept on screen only: never saved, never sent back. When each
model request ends, a dim row under its output reports
`▸ thought 1m53s · 4.8k tok · 42.7 tok/s`; open it to read the model's
reasoning for that step (up to 200 lines). The numbers are: the
time until the first answer text or tool call, the tokens generated and the
speed from the first streamed token to the end. If the server doesn't report
token counts, they are estimated and shown with `~`.

The sidebar hides itself when the terminal is narrower than 100 columns, and
comes back when you widen it.

## Working with the agent

### What it can do

| Tool | What it does | Asks first? |
| --- | --- | --- |
| `read` | read a file (2000 lines at a time) or a directory | no |
| `list` | list a directory | no |
| `glob` | find files by pattern, e.g. `**/*.go` | no |
| `grep` | search file contents | no |
| `edit` | replace exact text in a file | **yes**, shows the diff |
| `write` | create or overwrite a file | **yes**, shows the diff |
| `shell` | run a command (bash, zsh or sh) | **yes**, shows the command |

Big outputs are cut off at 2000 lines or 50 KB, so one command can't fill up
the context.

### Stopping it

Press **esc** (or **ctrl+c**) while it is working — thinking and tool
processing stop at once. The answer so far is kept and marked `[interrupted]`,
and you can carry on in the same session. Press ctrl+c again when it's idle to
quit.

### Switching models

Press **ctrl+o** to pick another model from any provider in your config.
Providers springcode can't talk to yet, such as native Anthropic, are shown
greyed out. You can switch mid-session, and the conversation continues on the
new model.

### Sessions

Every conversation is saved automatically.

- **ctrl+s** lists the sessions for the current folder. Pick one to continue
  it.
- `spring -c` continues the newest session in this folder.
- `spring -s <ID>` opens a specific session.

Sessions are saved in `~/.local/share/springcode/sessions/`, one file per
session.

### Approval rules

You can set defaults so you aren't asked every time. These are opencode's
`permission` settings:

```jsonc
{
  "permission": {
    "edit": "allow",   // edit and write files without asking
    "bash": "ask",     // ask before shell commands (the default)
    "write": "deny"    // never create or overwrite files
  }
}
```

Each value is `allow`, `ask` or `deny`. `edit` also covers `write`, unless you
set `write` yourself. `"permission": "allow"` allows edit, bash and write; MCP
tools still ask unless you allow them by name. `/config` changes these three
while springcode runs.

## Commands

Type `/` at the start of the input to open a filtered list of commands above
it. `up`/`down` move, `tab` completes, `enter` runs, `esc` closes the list.

| Command | What it does |
| --- | --- |
| `/model` (`/models`) | pick a model (`ctrl+o`) |
| `/sessions` | open a session (`ctrl+s`) |
| `/mcp` | manage the MCP servers (see below) |
| `/skills` | turn skills on or off (see [Skills](#skills)) |
| `/config` | change settings (see below) |
| `/new` | start a new session (refused while sub-agents run) |
| `/plan` | switch to PLAN mode |
| `/build` | switch to BUILD mode |
| `/sidebar` | show or hide the sidebar for this run |
| `/statusbar` | show or hide the status bar for this run |
| `/statusline` | configure which items the bottom bar shows (see below) |
| `/copy` | copy the last answer to the clipboard (OSC 52) |
| `/expand` | open all thinking rows and tool groups |
| `/collapse` | close them again |
| `/help` | list keys and commands |
| `/exit` (`/quit`) | quit at once |

`ctrl+p` opens the same commands as a centred, filterable menu with the key
hints. Text such as `/unknown` is not sent to the model.

### /mcp

A box with one row per configured server:

```
● github    local    5 tools   1.2k  running
◐ fs        local    0 tools      -  starting
○ context7  remote   0 tools      -  off
✗ broken    local    0 tools      -  failed: exec: "some-server": not found
```

| Key | Action |
| --- | --- |
| `up` / `down` | select a server |
| `space` / `enter` | turn it on or off now, and save `"enabled": true/false` for it |
| `r` | restart a local server; for a remote one, first enter its API key or header |
| `d` | remove the server (asks `remove <name>? y/n`) |
| `esc` / `q` | close; changes already made stay |

For a remote server, `r` asks `API key or header for <name> (value or
{env:NAME}):`. What you enter is saved as the `Authorization` header — as
`Bearer <value>`, unless it already contains a space — and the server
restarts. `{env:NAME}` keeps the key out of the file; a literal key works too.

A server defined in opencode's config is never removed or rewritten there:
turning it off adds `{"enabled": false}` for it to springcode's file, and `d`
says to use space instead.

### /config

A box with one row per setting. `enter` or `space` changes the selected one;
the change is saved at once and applies at once unless noted.

| Setting | Values |
| --- | --- |
| Default model | opens the model picker; sets `model` and switches this session |
| Config source | both → opencode → springcode (`configSource`, after a restart) |
| Skills source | both → opencode → springcode (`skills.source`, after a restart) |
| Show logo | on / off (`sidebar.logo`) |
| Section: session, model, context, files, mcp | on / off (`sidebar.sections`, order kept) |
| Sidebar min width | 80 / 100 / 120 / 140 (`sidebar.minWidth`) |
| Bottom bar | shown / hidden (`statusbar.hidden`) |
| Approve edit, bash, write | allow → ask → deny (`permission.*`), for the running agent too |
| MCP servers | opens `/mcp` |

**Where changes go.** `/mcp` and `/config` write only springcode's global file
(`$SPRINGCODE_CONFIG` or `~/.config/springcode/springcode.jsonc`, created if
missing, mode 0600), editing it in place so your comments and layout stay.
opencode's files are never written. With `configSource: "opencode"` nothing is
written at all (except `configSource` itself). A symlinked file is written
at its target, so the link stays: the boxes say `changes last
this session (configSource: opencode)` and changes apply until you quit.

### /statusline

Configures which items the bottom bar shows, in what order. It works like a
small tool: type it with arguments and the bar is set up that way.

```
/statusline show current path   # add the working directory to the bar
/statusline hide path           # remove an item
/statusline reset               # back to the default items
/statusline                     # no args: report what shows + how to change it
```

Items are matched by name, so `show current path`, `show dir` and `show cwd`
all add the working directory. The available items are `mode`, `model`, `ctx`,
`speed`, `files`, `agents`, `mcp` (the default set) plus `path`. Changes apply
at once and are saved to `statusbar.items` in springcode's file, like `/config`.

## Modes

`tab` switches between **BUILD** (orange pill), **PLAN** (sienna pill) and then
each of your [primary agents](#agents).
BUILD is the default and has every tool. In PLAN the model gets no `edit` or
`write` tool, `shell` and every MCP tool always ask for approval (even if
allowed in your config or with "always"), and a one-line instruction asks
it to propose a plan instead of changing files. If you switch while a turn is
running, the new mode starts with your next message.

## Keys

| Key | Action |
| --- | --- |
| `enter` | send the message |
| `shift+enter` / `alt+enter` | new line |
| `alt+↑` / `alt+↓` | select a ▸ row (thinking or tool group) |
| `enter` / `space` on a selected row | open or close it |
| `enter` on an empty input | expand folded diffs (when no row is selected) |
| `esc` | stop the running turn (thinking and tools); when idle, clears a selected row, then closes lists and menus |
| `ctrl+c` | stop the running turn; press twice to quit |
| `pgup` / `pgdn` | scroll the chat |
| `ctrl+o` | pick a model |
| `ctrl+s` | open a session |
| `ctrl+p` | open the command menu |
| `tab` | switch between BUILD, PLAN and your primary agents (completes a command while the `/` list is open) |
| `@` | at the start of the input, open the agent picker; `@name <task>` runs that agent |
| `/` | at the start of the input, open the command list |
| `y` / `a` / `n` / `esc` | approval box: yes / always this session / no / no |

## Command line

```sh
spring                              # open springcode in the current folder
spring -m lmonster/muse-glimmer     # use this model for this run
spring -c                           # continue the newest session here
spring -s 20261129-142233-ab12      # open a session by ID
spring --print "explain main.go"    # one answer, no UI (for scripts)
spring --config-source springcode   # which config files to read (see below)
```

`--print` prints the answer to stdout and one line per tool to stderr. It never
asks for approval: anything that would ask is refused. If the model started
sub-agents, it waits for them and answers their reports before exiting. The exit code is 0 when
it worked, 1 on a model or server error, and 2 on a config error, which names
the file and line.

## Configuration

springcode can read two config files with **the same syntax**:

- **opencode's file:** `~/.config/opencode/opencode.jsonc`, or `$OPENCODE_CONFIG`.
- **springcode's file:** `~/.config/springcode/springcode.jsonc`, or `$SPRINGCODE_CONFIG`.

Either one can hold `model`, `providers` (or opencode's older `provider`), `mcp`,
`permission` and `keybinds`. springcode's own interface settings go in either
file too. A project can add `opencode.json` or `springcode.json` in its folder.

Choose which files are used with `configSource` in springcode's global file:

| `configSource` | Files read (later ones win) |
| --- | --- |
| `"both"` (default) | opencode → springcode → project opencode → project springcode |
| `"opencode"` | only opencode's files (springcode's file still sets the interface options) |
| `"springcode"` | only springcode's files; opencode's are ignored |

For a single run, use `spring --config-source both|opencode|springcode`.

### Interface options

```jsonc
// ~/.config/springcode/springcode.jsonc
{
  "configSource": "both",
  "sidebar": {
    "sections": ["logo", "session", "model", "context", "files", "agents", "mcp"], // which, and in what order
    "logo": true,                                                        // false hides the logo
    "minWidth": 100                                                      // hide the sidebar below this width
  },
  "statusbar": {
    "hidden": false,                                                      // true hides the bottom bar
    "items": ["mode", "model", "ctx", "speed", "files", "agents", "mcp"]  // which items show; /statusline edits this
  }
}
```

### Context window size

The context percentage needs to know how big the model's window is. springcode
asks LM Studio for it automatically. For other providers, or to override it, set
it per model:

```jsonc
"models": { "qwen3.8-27b": { "modelID": "qwen/qwen3.8-27b", "limit": { "context": 32768 } } }
```

### MCP servers

springcode starts every server in your `mcp` config in the background when it
opens — the screen appears at once — and adds each server's tools to the agent
from the next request after it is running, like opencode does. A local server is a command that
speaks MCP over stdin/stdout; a remote one is a streamable-HTTP url:

```jsonc
{
  "mcp": {
    // stdio: springcode runs this command and talks to it on stdin/stdout
    "github": {
      "command": ["npx", "-y", "@modelcontextprotocol/server-github"],
      "environment": { "GITHUB_TOKEN": "{env:GITHUB_TOKEN}" },  // extra variables for the process
      "cwd": "~/projects/github-mcp"                            // optional; ~ works, a relative path is relative to this file
    },
    // remote: springcode speaks streamable HTTP to this url
    "context7": {
      "type": "remote",
      "url": "https://mcp.context7.com/mcp",
      "headers": { "Authorization": "Bearer {env:CONTEXT7_KEY}" }  // sent with every request
    },
    "broken": { "command": ["npx", "-y", "some-server"], "disabled": true }  // skip this one
  }
}
```

Each server gets 15 seconds to connect and list its tools, and each tool call
120 seconds. A server that fails does not stop springcode; it shows up as `✗`
in the sidebar and `/mcp`, with the reason, and you can start it again from
`/mcp`. If a server goes away mid-session it becomes `✗ connection lost` and
its tools are no longer offered. A local server's stderr goes to
`~/.local/share/springcode/mcp/<server>.log` (up to 1 MB per start).

The name `builtin` is reserved (it labels the built-in tools' token cost); a
server with that name shows as `✗` until you rename it.

Tools are named `<server>_<tool>` (for example `github_search_repos`), and each
one is its own permission action, so you can allow or deny them individually:

```jsonc
{ "permission": { "github_search_repos": "allow" } }
```

By default every MCP tool asks before it runs, and in PLAN mode it always
asks. [`/mcp`](#mcp) shows the servers and turns them on and off. The
sidebar's **MCPs** section and the status bar's `mcp n/m` item (running out of
configured) show the same state at a glance; the item hides itself when no
servers are configured. In `--print` mode springcode waits for every server
before the first request, and MCP tools that would ask are refused like
everything else — allow them in `permission` to use them there. Remote
servers use streamable HTTP only (no SSE fallback).

## Agents

An agent is a model plus its own instructions. Use them to hand easy jobs to a
small model while your main chat stays on a big one. springcode reads opencode's
agent files, so existing ones work.

| Folder | Read when |
| --- | --- |
| `~/.config/opencode/agents/*.md` | `configSource` is `both` or `opencode` |
| `~/.config/springcode/agents/*.md` | `configSource` is `both` or `springcode` |
| `<project>/.opencode/agents/*.md` | `configSource` is `both` or `opencode` |
| the `agents` block in a config file | with that file (opencode's older `agent` block works too) |

Later ones win when two share a name; the file name is the agent's name.
A file that can't be read is skipped and the reason is shown when springcode
starts.

`~/.config/springcode/agents/muse.md`:

```markdown
---
description: Quick, easy tasks: renames, small edits, simple questions
mode: subagent
model: lmonster/muse-glimmer
steps: 10
tools:
  shell: false
---
You are Muse. Do the task you are given, briefly. Finish with a short report
of what you did.
```

The body is the agent's prompt. The fields:

| Field | Meaning |
| --- | --- |
| `description` | what the agent is for. The main model picks sub-agents by it. **An agent without one is not offered as a sub-agent.** |
| `mode` | `primary`, `subagent` or `all` (the default) |
| `model` | `provider/model`. Default: the model you are using right now |
| `prompt` | the instructions, if not in the body. `{file:path}` reads a file next to the agent file |
| `tools` | tool name to `true`/`false`; `{ "skill": false }` hides the skill tool |
| `permission` | same syntax as the top-level `permission` |
| `steps` | most tool rounds per run (default 25). Then it is asked for its report |
| `temperature` | accepted but **not used yet** |
| `disable` | `true` turns the agent off |
| `hidden` | the model can call it, but it isn't offered for `@` |

### Running a sub-agent

- **`@name <task>`** in the input runs that agent directly; the main model is
  not involved. Typing `@` opens a picker.
- **The model starts one itself.** When there is at least one sub-agent, the
  main model gets a `subagent` tool whose description lists the agents. It
  returns at once, and the sub-agent works in the background in its own session
  with fresh context. When it finishes, its final report reaches the main model
  as a `<background-result agent="muse" id="…">…</background-result>` message.
  If the main model is busy it arrives with the next request; if it is idle, a
  new turn starts on its own. Reports from `@` launches are shown and added to
  the history, but do not start a turn. The model can send a follow-up to a
  sub-agent by passing its `sessionID`.
- Sub-agents cannot start sub-agents, and use the normal built-in tools minus
  what their `tools` turn off, even while a primary agent is selected.
- At most `subagents.maxParallel` run at once (default 3); the rest show as
  `queued`:

```jsonc
{ "subagents": { "maxParallel": 2 } }
```

In the chat a sub-agent is one row, `◆ muse · fix typo · 4 calls · 3.1k tok · 12s · done`,
that opens to its transcript. The sidebar's **Agents** section lists each one
with its model, state and tokens, and the bottom bar's `agents` item counts
running over total. When a sub-agent asks to edit, write or run something, the
usual approval box appears, labelled `muse wants to …`; grants are per agent.
Prompts that arrive while you are typing wait until the input is empty and idle
for half a second, so a typed letter can't answer them. **esc** cancels the
sub-agents the model started.

### Primary agents

An agent with mode `primary` or `all` (and not `hidden`) joins the **tab**
cycle after BUILD and PLAN, with its name in capitals in the mode pill. While it
is selected, its model, prompt, tools and permissions apply to the main chat.
Agents named `build` or `plan` are left out, since those are the built-in modes.
Its `steps` and `temperature` are not applied yet.

### Models on LM Studio

If a sub-agent's model is on an LM Studio server and isn't loaded, springcode
asks `load <model> on <provider>? y/n`. **y** loads it (next to what is
already loaded) while the agent waits; **n** fails that sub-agent with
`model not loaded`. springcode never unloads a model. Other providers are not
checked. In `--print` mode nobody can answer, so the model stays unloaded.

While sub-agents run, `/new` and opening another session are refused, so no
report is lost. In `--print` mode springcode waits for the sub-agents and
answers their reports before it exits.

## Skills

A skill is a set of instructions the model loads only when it needs them, so
unused skills cost almost no context. It is a folder with a `SKILL.md`:

`~/.config/springcode/skills/release-notes/SKILL.md`:

```markdown
---
name: release-notes
description: Write release notes from the git log in our house style
---
1. Run `git log --oneline <last-tag>..HEAD`.
2. Group the changes under Added, Fixed and Changed.
3. Follow the tone in `style.md` next to this file.
```

`name` and `description` are both required. Other files in the folder are
resources; the model reads them with `read` when the skill points at them.

springcode uses only its own skills and opencode's. `skills.source` picks which
(it is separate from `configSource`):

| Folder | Read when `skills.source` is |
| --- | --- |
| `~/.config/opencode/skills/` | `both` (default) or `opencode` |
| `<project>/.opencode/skills/` | `both` or `opencode` |
| `~/.config/springcode/skills/` | `both` or `springcode` |
| `<project>/.springcode/skills/` | `both` or `springcode` |
| folders in `skills.paths` | always |

Later rows win when two skills have the same name, so with `both` a springcode
skill replaces an opencode one of the same name. Other tools' folders, such as
`.claude/skills`, are never read. Each folder is searched up to 4 levels deep
for folders holding a `SKILL.md`; a skill's own sub-folders are its resources,
not more skills, and hidden folders and `node_modules` are skipped. Change the
source in `/config` (**Skills source**) or in the file; it applies at the next
start.

The model gets a `skill` tool whose description lists each skill as
`- name: description`; calling it with a name returns the body and the list of
the folder's other files. It only reads, so it never asks for approval, in PLAN
too. Its cost shows as its own `skills` row under **tools** in the sidebar's
context breakdown, next to `builtin` and any MCP servers.

`/skills` lists the skills with their source and description. **space** turns
the selected one off or on, saved at once as `skills.disabled`:

```jsonc
{
  "skills": {
    "source": "both",                // both | springcode | opencode
    "paths": ["~/team-skills"],      // extra folders to read
    "disabled": ["release-notes"]    // skills to hide from the model
  }
}
```

## Customising the sidebar

Every sidebar section is one small Go file in `internal/ui/sections`. To add your
own, create a file like this:

```go
package sections

import (
	"time"

	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

type clock struct{}

func (clock) ID() string    { return "clock" }
func (clock) Title() string { return "Clock" }
func (clock) View(s panel.State, width int) string {
	return time.Now().Format("15:04")
}

func init() { panel.RegisterSection(clock{}) }
```

Then add `"clock"` to `sidebar.sections` and rebuild. `panel.State` holds
everything the sidebar knows: model, context breakdown, modified files, session
title, folder and mode. The colours live in `internal/ui/palette`, and the
prompts sent to the model are plain text files in `prompts/`, so you can read and
change every token springcode sends.

## Troubleshooting

| You see | What it means |
| --- | --- |
| `Cloudflare tunnel error (530): server unreachable` | The server behind the tunnel is offline. Start LM Studio or `cloudflared`, then send again. |
| `no model configured` (exit 2) | No `model` is set and no supported provider was found. Add a provider (see Quick start). |
| `…opencode.jsonc:12: …` (exit 2) | A typo in that config file at that line. Comments and trailing commas are fine. |
| `modified files unavailable: git not found` | Install git. Everything else keeps working. |
| `modified files unavailable: project too large` | You started springcode in your home folder or `/`, or the folder was too big to snapshot within 10 s. Start it inside a project folder. |
| `waiting for snapshot…` | springcode is noting the starting state of your files. Your message is sent as soon as that's done. Press esc to cancel. |
| Context shows `? ` instead of a percentage | The window size is unknown. Set `limit.context` for the model. |
| A provider is greyed out in ctrl+o | It isn't OpenAI-compatible. Native Anthropic and Gemini support is planned. |

## What's next

springcode is built in phases. Phase 1, the core, and agents and skills are done.
Coming up:

1. **Finishing agents:** apply `temperature` and `steps` to primary agents.
2. **The rest of opencode:** context compaction, undo, custom commands,
   `AGENTS.md`, webfetch, todo, themes and keybinds, LSP and Code Mode.
3. **Benchmark:** springcode vs opencode on the same model and task (startup,
   memory, tokens).

### Baseline

First-request tokens (system prompt and tools, empty chat): _to be measured on
the first real run._

## Credits

The system prompt and tool descriptions are adapted from
[opencode](https://github.com/sst/opencode) (MIT). See `prompts/CREDITS.md`.
The UI is built with Charm's [Bubble Tea](https://github.com/charmbracelet/bubbletea),
[Lip Gloss](https://github.com/charmbracelet/lipgloss),
[Bubbles](https://github.com/charmbracelet/bubbles) and
[Glamour](https://github.com/charmbracelet/glamour).
