---
title: Tools for AI agents
description: Offer operations as tools over the Model Context Protocol, without giving an agent any key.
weight: 70
keywords: [mcp, llm, model context protocol, function calling]
---
AI agents use other systems through the [Model Context Protocol](https://modelcontextprotocol.io), or MCP for short. Loom speaks it, so an operation becomes a tool with a few words more. A call by an agent is checked, signed and moved to another key like any other call. The agent never sees a key of the API.

The examples continue the [quickstart](../start/quickstart.md) and use its variables.

## Turn an operation into a tool

Add a `tool` with a `description`. The rest of the operation stays as it was:

```bash
curl -sS -X PUT $LOOM/admin/v1/services/acme/operations/get-item -H "$ADMIN" -d '{
  "method": "GET",
  "path": "/v1/items/{id}",
  "request": {
    "path": {
      "properties": {
        "id": {"type": "integer", "minimum": 1, "description": "Item number"}
      }
    }
  },
  "response": {"projection": {"id": "/id", "title": "/name"}},
  "tool": {
    "description": "Looks up a catalog item. Use it before you quote a title."
  }
}' | jq -c .spec.tool
```

```json {output=true}
{"description":"Looks up a catalog item. Use it before you quote a title."}
```

## Create a caller for the agent

Each agent gets a caller of its own, with the services that it needs, a limit, and an end:

```bash
curl -sS $LOOM/admin/v1/callers -H "$ADMIN" -d '{
  "name": "assistant",
  "role": "client",
  "services": ["acme"],
  "rate_limit": {"requests": 60, "per": "1m"},
  "expires_at": "2027-06-30T00:00:00Z"
}' | jq -r '"AGENT_TOKEN=" + .token' >> .env
. ./.env
export AGENT="Authorization: Bearer $AGENT_TOKEN"
```

An agent in a loop then slows down itself, but not your other applications.

## Connect the agent

An MCP client needs an address and a header. The address is `/mcp` for all tools that the caller may use, or `/mcp/acme` for those of one service. In Claude Code:

```sh
claude mcp add --transport http loom $LOOM/mcp \
  --header "Authorization: Bearer $AGENT_TOKEN"
```

Many other clients read a JSON file. The names of the fields differ a little from one to the next, so check the documentation of yours:

```json {file="mcp.json"}
{
  "mcpServers": {
    "loom": {
      "type": "http",
      "url": "http://127.0.0.1:8080/mcp",
      "headers": {"Authorization": "Bearer loom_…"}
    }
  }
}
```

> [!NOTE]
> Leave `Idempotency-Key` out of the fixed headers of a client. Loom would take every later call for a repetition of the first.

## See what the agent sees

You can ask by hand which tools there are, and call one:

```bash
mcp() {
  curl -sS $LOOM/mcp -H "$AGENT" -H "Content-Type: application/json" \
    -H "Accept: application/json, text/event-stream" -d "$1"
}
mcp '{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}' \
  | jq '.result.tools[] | {name, inputSchema, annotations}'
mcp '{
  "jsonrpc": "2.0", "id": 2, "method": "tools/call",
  "params": {"name": "acme__get-item", "arguments": {"id": 7}}
}' | jq -c .result.structuredContent
```

```json {output=true}
{
  "name": "acme__get-item",
  "inputSchema": {
    "type": "object",
    "properties": {
      "id": {"type": "integer", "minimum": 1, "description": "Item number"}
    },
    "required": ["id"],
    "additionalProperties": false
  },
  "annotations": {
    "readOnlyHint": true,
    "destructiveHint": false,
    "idempotentHint": true
  }
}
{"id":"7","title":"Item 7"}
```

The name is made of service and operation with two underscores between them. The parameters of path, query, headers and body become one flat list, because models fill that in more reliably than nested objects.

## Make tools that work well

**Write the description for somebody who knows nothing else.** Say what the tool does and when to use it. Describe parameters in the schemas, with units and examples. The `description` of the service helps an agent to find the right tool among many.

**Offer few tools.** Models choose worse the more they see. If an agent needs three operations, give a `tool` to three. An operation without one still works for your applications.

**Keep answers small.** Everything that a tool returns fills the memory of the agent and costs tokens, so give each tool a `projection`. If an answer has more than 48 KiB, the agent only gets its beginning and the advice to ask for less. Change that with `max_result_bytes` if you must.

**Say what is dangerous.** `GET` is announced as reading and everything else as destructive. Agents use this to decide whether to ask a person first. If a `POST` only searches, say so:

```json operation
{
  "method": "POST",
  "path": "/v1/search",
  "request": {
    "body": {
      "type": "object",
      "additionalProperties": false,
      "required": ["query"],
      "properties": {
        "query": {"type": "string", "description": "Words of its name"}
      }
    }
  },
  "idempotent": true,
  "tool": {"description": "Finds items by name.", "read_only": true}
}
```

**Limit what can go wrong.** Such hints are advice, not a lock. What an agent must never do should not be a tool, or not be possible with the key that you put into the pool.

## When something goes wrong

Whatever happens, the agent is told in words that it can act on: which argument is wrong, what the API has answered, or how many seconds to wait. In the logs of Loom each call is a line `tool call` with the name of the caller, the operation and the status.

If a tool is missing from the list, one of these is the reason:

- The operation has no `tool`.
- The caller may not use the service. `GET /admin/v1/me` with its token shows the list.
- The service is disabled.
- The client still shows an old list. Clients may keep it for a minute, and some until they are restarted.

[MCP endpoint](../reference/mcp.md) has the details of the protocol.
