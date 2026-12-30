---
title: MCP endpoint
description: How Loom speaks the Model Context Protocol.
weight: 50
keywords: [model context protocol, json-rpc, tools]
---
Through the Model Context Protocol (MCP), AI agents use operations as tools. [Tools for AI agents](../guides/agents.md) shows how to set that up. This page is for those who write a client, or want to know exactly what an agent gets.

## Endpoints

| Address | Tools |
| --- | --- |
| `/mcp` | of all services that the caller may use |
| `/mcp/{service}` | of this service only |

- **Transport:** streamable HTTP. Every message is a `POST`, and every answer is JSON, not a stream.
- **Sign-in:** the token of a caller as `Authorization: Bearer TOKEN`. The caller needs the scope `route:operation`. Loom does not offer OAuth.
- **No sessions:** every request stands alone, so that any process of Loom can answer it.
- **Versions:** Loom is tested with the versions 2025-06-18 to 2026-07-28 of the protocol.
- **One message per request.** Several at once are refused with `batch_unsupported`.
- **No web pages.** A request that a browser sends from another site is refused with `cross_origin`.

## Methods

| Method | Answer |
| --- | --- |
| `initialize`, `server/discover` | The name and version of Loom. If services have a `description`, the instructions for the agent list them |
| `tools/list` | The tools that this caller may use, all on one page |
| `tools/call` | The [result](#results) of an operation |
| `ping` | An empty answer |

Notifications are accepted and ignored. Everything else, such as resources and prompts, does not exist.

An agent may keep the list of tools for 60 seconds, and Loom does not tell it about changes.

## Tools

| Field | Comes from |
| --- | --- |
| `name` | the names of the service and the operation, with two underscores between them |
| `description` | `tool.description` |
| `inputSchema` | the schemas of `request`, [as one list or in four parts](operation.md#as-a-tool). References are filled in, because many agents cannot follow them |
| `outputSchema` | `response.projection`, or `response.schema` if it describes an object. Otherwise it is missing |
| `annotations.readOnlyHint` | `tool.read_only`, or the method |
| `annotations.destructiveHint` | `tool.destructive`, or `true` for everything that is not read-only |
| `annotations.idempotentHint` | `idempotent`, or the method |

An operation that cannot be offered is missing in the list, and the log says `tool left out` with the reason.

## Results

| What happened | What the agent gets |
| --- | --- |
| The API has answered with JSON or text | the text. With an `outputSchema`, the same also as `structuredContent` |
| with a picture (PNG, JPEG, GIF, WebP) | the picture |
| with other data | a sentence with its size and type |
| with nothing | a sentence that says so |
| with more than `max_result_bytes` | an error with the first 2 KiB, and the advice to ask for less instead of repeating the call |
| with a status other than 2xx | an error with the status and up to 8 KiB of the answer |
| Loom has refused the request | an error with the reason, the arguments that are wrong, and when to try again |
| The tool does not exist, or the caller may not use it | the JSON-RPC error `-32602`, `unknown tool` |

An error is a result with `"isError": true`, so that the model reads it and can correct itself.

## Limits

A call of a tool counts like any other request: the quotas of the keys, the `rate_limit` of the caller, timeouts and `max_wait` all hold. With the version 2026-07-28 of the protocol, Loom also stops the request to the API if the agent hangs up.

With the header `Idempotency-Key`, Loom carries out a call [only once](route-api.md#send-something-only-once). Do not set it as a fixed header of the client, or every call after the first would be refused or answered from memory.
