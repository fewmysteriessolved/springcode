# springcode

A terminal coding agent. You type a task, and the model reads your code, edits
files and runs commands, asking before it changes anything. The sidebar shows
how many tokens the system prompt, the tools and the chat use. A Go rewrite of
[opencode](https://github.com/sst/opencode) with a [Charm](https://charm.land)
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
spring --print "…"   # one answer, no UI
```

Approve edits and commands with `y` (yes), `a` (always) or `n` (no).
`esc` stops a turn. `tab` switches BUILD / PLAN mode. `ctrl+c` twice quits.

| Command | |
| --- | --- |
| `/model` | pick a model (`ctrl+o`) |
| `/sessions` | open a saved session (`ctrl+s`) |
| `/new` | new session |
| `/plan`, `/build` | read-only or full mode |
| `/mcp` | manage MCP servers |
| `/skills` | turn skills on or off |
| `/config` | settings |
| `/copy` | copy the last answer |
| `/expand`, `/collapse` | open or close folded rows |
| `/help` | all keys and commands |
| `/exit` | quit |

`ctrl+p` opens all commands as a menu.

## Create an agent

An agent is a model with its own instructions, e.g. a small model for easy jobs.
Add a file to `~/.config/springcode/agents/` (or `<project>/.opencode/agents/`);
the file name is the agent's name.

`~/.config/springcode/agents/muse.md`:

```markdown
---
description: Quick, easy tasks: renames, small edits, simple questions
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
