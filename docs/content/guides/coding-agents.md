---
title: Skill for coding agents
description: Teach a coding agent to set up Loom, move your code over and find out why a call fails.
weight: 110
keywords: [claude code, download, assistant]
---
An [Agent Skill](https://agentskills.io) is a folder with instructions that a coding agent reads when a task calls for them. The one for Loom covers the work of these guides: putting an API behind Loom, moving a project's calls over, offering operations as tools and finding out why a call fails. It also tells the agent to keep your keys out of the conversation.

## Install it

Download [loom-proxy.zip](https://github.com/R-zin/Loom/raw/main/website/loom-proxy.zip) and unpack it where your agent looks for skills:

| Agent | Folder |
| --- | --- |
| Claude Code | `~/.claude/skills` |
| Codex, GitHub Copilot, Gemini CLI, OpenCode | `~/.agents/skills` |

```sh
mkdir -p ~/.claude/skills && unzip loom-proxy.zip -d ~/.claude/skills
```

To share the skill with everybody who works on a project, unpack it into `.claude/skills` or `.agents/skills` of the project instead, and commit it.

Or let an installer put it in place for every agent that you use:

```sh
npx skills add R-zin/Loom
```

This runs an [installer by Vercel](https://github.com/vercel-labs/skills), which reports anonymous usage data unless you set `DISABLE_TELEMETRY=1`.

## Use it

Say what you need. The agent finds the skill by itself:

- "Set up Loom for this project and move our API calls over to it."
- "Add the operations for creating and listing invoices to Loom."
- "Calls to acme fail with credentials_rejected. Find out why."

Put the keys of the APIs into a file such as `.env` before you begin, and let git ignore it. The agent uses the names of the variables and never needs to see their values.

## Give the agent a token of its own

An agent that only calls operations needs no more than the role `client`. For setting things up, create a caller that ends soon:

```json caller
{"name": "coding-agent", "role": "operator", "expires_at": "2027-01-31T18:00:00Z"}
```

An `operator` manages services, keys and operations, but cannot create callers or use the API itself. If the agent shall also do that, give it the role `admin`, and delete the caller when the work is done.

## What is in it

The skill is part of the repository, in [`skills/loom-proxy`](https://github.com/R-zin/Loom/tree/main/skills/loom-proxy), and grows with Loom. Its commands are run by the tests of Loom, like those of this documentation.
