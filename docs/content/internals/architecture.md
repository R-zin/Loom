---
title: Architecture
description: The parts of Loom, how a request passes through them, and what is stored where.
weight: 10
keywords: [design, components, source code]
---
Loom is one program, written in Go. It keeps its data in SQLite or PostgreSQL, and in memory whatever has to be fast. The console is a set of files inside the program. It uses the admin API like everybody else.

## The way of a request

{{< parts >}}

1. **Who.** `auth` looks for the caller that the token belongs to. `httpapi` checks its scope, its services and its rate limit.
2. **What.** `proxy` takes the service from its catalog, a copy in memory. `compiler` checks the parameters with the help of `schema`, and builds the request from the values that it has checked.
3. **Which key.** `balancer` picks a key that is ready, and counts the request against its quota. [How Loom picks a key](picking-a-key.md) has the rules.
4. **Sign.** `vault` decrypts the key, and `compiler` adds it to the request. This is the last change to it, so nothing that a caller sends can replace the key. It happens anew for each try.
5. **Where.** `egress` checks the address at the moment of connecting, and the request goes out.
6. **The answer.** `balancer` learns from it how the key is doing. `proxy` decides whether this was it, or whether another key or another try is needed. It also removes the key from the answer, should it be in there. At the end, `compiler` takes out the parts that the operation names.
{.steps}

A call of a tool takes the same way. `httpapi` only turns its arguments into parameters, and the answer into the result of a tool.

Most requests never touch the database. A process only asks it for a service or a caller that it does not know yet, and again when its copy is older than five seconds.

## Packages

| Package | What it does |
| --- | --- |
| `cmd/loom` | Starts the server, and has the [commands](../reference/commands.md) |
| `cmd/mockupstream` | Starts the fake API |
| `internal/app` | Puts the parts together, starts and stops them |
| `internal/auth` | Finds and manages callers |
| `internal/balancer` | Picks keys. Has the strategies, quotas, rests and breakers |
| `internal/compiler` | Turns an operation and its parameters into a request or a tool, and an answer into what the caller gets |
| `internal/config` | Reads the settings |
| `internal/console` | Serves the console |
| `internal/domain` | Defines services, keys, operations and callers, with their rules. It needs nothing but the standard library |
| `internal/egress` | Decides where Loom may connect to |
| `internal/httpapi` | Speaks HTTP and MCP with the outside |
| `internal/lru` | A cache with an upper limit |
| `internal/mockupstream` | The fake API for trials and tests |
| `internal/proxy` | Leads a request through all this, with repeated tries, hedging and streams |
| `internal/redact` | Keeps secrets out of the log, should one get there by mistake |
| `internal/registry` | Is behind the admin API: applies the rules, encrypts keys, stores everything |
| `internal/schema` | Checks values against a JSON Schema, within limits of time and memory |
| `internal/secret` | A type for secrets that cannot be printed by accident |
| `internal/storage` | Reads and writes the database |
| `internal/telemetry` | Metrics, traces and request IDs |
| `internal/vault` | Encrypts and decrypts |

## What is stored where

| What | Where | Until when |
| --- | --- | --- |
| Services, operations, and keys with their quotas | in the database. Each process has a copy of those that it uses | you delete them |
| Secrets of the keys | in the database, [encrypted](../operate/security.md). They are only decrypted to sign a request | you replace them |
| Tokens of the callers | nowhere. The database has a SHA-256 hash of each | you replace them |
| Master keys | in the environment of the process, never in the database | you change the setting |
| Counted quotas, rests, breakers, requests under way | in the memory of each process | it stops |
| Answers for idempotency keys | in the memory of each process | 24 hours at most |

It follows that several processes share the database and nothing else. [Run more than one](../operate/production.md#run-more-than-one) says what that means for quotas.

## Libraries

Loom uses few libraries, and these for things that are easy to get wrong:

| Library | For |
| --- | --- |
| `github.com/santhosh-tekuri/jsonschema` | JSON Schema |
| `github.com/modelcontextprotocol/go-sdk` | the Model Context Protocol |
| `github.com/jackc/pgx` | PostgreSQL |
| `modernc.org/sqlite` | SQLite, translated to Go, so that no C compiler is needed |
| `github.com/prometheus/client_golang` | metrics |
| `go.opentelemetry.io/otel` | traces |
| `golang.org/x/sync`, `golang.org/x/text` | additions to the standard library |

Encryption, HTTP and the router come from the standard library of Go.
