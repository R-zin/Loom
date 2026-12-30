# Loom

Loom is a schema-driven API router and key-pool proxy, written in Go. You register third-party
services and a pool of API keys for each. Clients then send a service name, an operation and
parameters. Loom validates the parameters against JSON Schema, builds the request, picks a key that is
not rate limited, signs it and sends it. A 429 on one key moves the request to another key instead of
failing the caller, and no client needs an SDK or sees a provider's key. AI agents can use the same
operations as tools, over the Model Context Protocol.

This page is an overview. The [documentation](https://r-zin.github.io/Loom/) has step-by-step guides, advice for
production and a reference of every endpoint, field, error and setting.

- [Quickstart](#quickstart)
- [Console](#console)
- [Describing operations](#describing-operations)
- [Tools for AI agents](#tools-for-ai-agents)
- [Skill for coding agents](#skill-for-coding-agents)
- [Routing and rate limits](#routing-and-rate-limits)
- [Access control](#access-control)
- [Architecture](#architecture)
- [Running in production](#running-in-production)
- [Development](#development)

## Quickstart

You need Docker, `make`, `openssl`, `curl` and `jq`. This starts Loom, PostgreSQL, Prometheus and a fake
API that allows each key 5 requests per 10 seconds:

```bash
make up          # writes random secrets to .env on first use
. ./.env
export LOOM=http://127.0.0.1:8080 ADMIN="Authorization: Bearer $LOOM_ADMIN_TOKEN"
```

Register the fake API and three keys:

```bash
curl -sS $LOOM/admin/v1/services -H "$ADMIN" -d '{
  "name": "acme",
  "base_url": "http://mockupstream:9000",
  "auth": {"type": "bearer"},
  "policy": {"strategy": "round_robin", "max_attempts": 3, "timeout": "10s"}
}' | jq

for n in 1 2 3; do
  curl -sS $LOOM/admin/v1/services/acme/keys -H "$ADMIN" \
    -d "{\"label\": \"key-$n\", \"secret\": \"demo-key-$n\"}" | jq -c '{id, label, status}'
done
```

Register an operation. The schemas say what clients may send; the projection says what they get back:

```bash
curl -sS -X PUT $LOOM/admin/v1/services/acme/operations/get-item -H "$ADMIN" -d '{
  "method": "GET",
  "path": "/v1/items/{id}",
  "request": {
    "path":  {"properties": {"id": {"type": "integer", "minimum": 1}}},
    "query": {"type": "object", "additionalProperties": false,
              "properties": {"tag": {"type": "array", "items": {"type": "string"}, "maxItems": 5}}}
  },
  "response": {"projection": {"id": "/id", "title": "/name", "first_tag": "/tags/0"}}
}' | jq
```

Create a client. The token is shown only once:

```bash
export TOKEN=$(curl -sS $LOOM/admin/v1/callers -H "$ADMIN" -d '{"name": "web-app", "role": "client", "services": ["acme"]}' | jq -r .token)
```

Call the operation:

```bash
curl -sS $LOOM/v1/route -H "Authorization: Bearer $TOKEN" -d '{
  "service": "acme",
  "operation": "get-item",
  "params": {"path": {"id": 7}, "query": {"tag": ["new"]}}
}' | jq
```

```json
{
  "request_id": "req_…",
  "service": "acme",
  "operation": "get-item",
  "status": 200,
  "headers": {"Content-Type": ["application/json"]},
  "body": {"first_tag": "new", "id": "7", "title": "Item 7"},
  "attempts": [{"key_id": "key_…", "status": 200, "outcome": "success", "duration_ms": 22}],
  "duration_ms": 23
}
```

Now use up the pool. One key would refuse the sixth request; three keys together serve 15. After that
Loom answers 429 itself, with a `Retry-After`, and leaves the upstream alone until the first key recovers:

```bash
sleep 10
for i in $(seq 18); do
  curl -sS -o /dev/null -w "%{http_code} " $LOOM/v1/route -H "Authorization: Bearer $TOKEN" \
    -d "{\"service\": \"acme\", \"operation\": \"get-item\", \"params\": {\"path\": {\"id\": $i}}}"
done; echo
curl -sS $LOOM/admin/v1/services/acme/status -H "$ADMIN" | jq -c '.keys[]'
sleep 10  # let the pool recover for the examples below
```

Metrics are in Prometheus at <http://127.0.0.1:9091>; try `sum by (reason) (loom_cooldowns_total)`.
`make down` stops the stack and keeps its data.

## Console

Services, keys, operations and callers can also be managed in a browser, at <http://127.0.0.1:8080/console/>. Sign in
with `LOOM_ADMIN_TOKEN` or the token of a caller; the console offers what that token permits.

![The console, showing five keys of a service. Two are ready, one rests at its limit, one was refused and one is disabled.](docs/console.png)

Each key is a thread that shows the last two minutes: taut while the key is ready, slack while it rests, cut while
the provider refuses it or fails. Point at a thread to see what happened when. The console takes note of this while
you look, so a thread begins when you open the page and has gaps where its tab was hidden. Under *Operations* you can
send a request and see which keys it went through.

The console is part of the binary, loads nothing from other hosts and uses the admin API like any other client. A
token stays in its browser tab and is forgotten when the tab closes. `LOOM_CONSOLE=false` switches the console off.

## Describing operations

An operation is a method, a path template and up to four JSON Schemas (draft 2020-12 unless `$schema`
says otherwise). Register it under a name, or send it inline with the request, which suits programs that
come with descriptors of their own.

**A chat completion**, with an idempotency key so that a retry by the client cannot run it twice:

```bash
curl -sS -X PUT $LOOM/admin/v1/services/acme/operations/chat -H "$ADMIN" -d '{
  "method": "POST",
  "path": "/v1/messages",
  "request": {
    "body": {
      "type": "object",
      "required": ["model", "prompt"],
      "additionalProperties": false,
      "properties": {
        "model":  {"enum": ["small", "large"]},
        "prompt": {"type": "string", "minLength": 1, "maxLength": 20000},
        "stream": {"type": "boolean"}
      }
    }
  },
  "timeout": "60s"
}' >/dev/null

curl -sS $LOOM/v1/route -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: order-42" -d '{
  "service": "acme", "operation": "chat",
  "params": {"body": {"model": "small", "prompt": "Hello"}}
}' | jq .body
```

**The same as a stream.** With `"stream": true` Loom relays the upstream response as it arrives:

```bash
curl -sSN $LOOM/v1/route -H "Authorization: Bearer $TOKEN" -d '{
  "service": "acme", "operation": "chat", "stream": true,
  "params": {"body": {"model": "small", "prompt": "one two three", "stream": true}}
}'
```

**An inline schema.** The caller needs the `route:inline` scope, for example through the role `agent`:

```bash
curl -sS $LOOM/v1/route -H "$ADMIN" -d '{
  "service": "acme",
  "schema": {"method": "GET", "path": "/v1/items/{id}", "request": {"path": {"properties": {"id": {"type": "string"}}}}},
  "params": {"path": {"id": "42"}}
}' | jq .body
```

**Raw pass-through**, for clients that already speak the provider's API, is at
`/v1/proxy/{service}/{path}`. The service must set `"allow_passthrough": true` in its policy, and the
caller needs `route:passthrough`. Nothing is validated.

Rules worth knowing:

- A part of the request without a schema may not be sent at all. Path parameters are the exception: the
  template declares them, and each becomes exactly one path segment, so `../` cannot escape. `{rest...}`
  spans several segments.
- What was validated is what is sent: the body is re-encoded from the parsed value. `default` is an
  annotation in JSON Schema and is not filled in.
- `$ref` works within a schema. References to files and URLs are refused.
- Schemas and values can come from anyone, so there is a limit to the work they may cause. A schema that is
  too complex, or too expensive to check a value against, gets a 422 instead of keeping the server busy.
  Numbers may have up to 400 digits, written out in full.
- `"content_type": "application/x-www-form-urlencoded"` in `request` sends the body as a form.
- `"idempotent": true` permits retries and hedging of a POST. By default only GET, HEAD, PUT and
  DELETE are repeated once the upstream may have acted on them. A 429 is always safe to retry.

### Responses

`POST /v1/route` answers **200 whenever the upstream gave an answer, even a 4xx or 5xx**, and puts the
upstream's status in `status` and in the `X-Loom-Upstream-Status` header. Any other status is an error of
Loom's own, which includes the case that every key was rate limited or rejected:

```json
{"error": {"code": "validation_failed", "message": "the request is invalid", "request_id": "req_…",
           "details": [{"field": "path/id", "message": "got string, want integer"}]}}
```

| Status | Codes | Meaning |
| --- | --- | --- |
| 400, 413, 422 | `invalid_json`, `body_too_large`, `validation_failed`, `idempotency_mismatch` | Fix the request |
| 401, 403 | `unauthorized`, `forbidden`, `inline_disabled`, `passthrough_disabled`, `service_disabled` | Token, scope or policy |
| 429 | `rate_limited` | Every key is limited; see `Retry-After` |
| 429 | `caller_rate_limited` | The caller's own limit |
| 502 | `upstream_unreachable`, `credentials_rejected`, `response_mismatch`, `response_too_large`, `egress_blocked` | The upstream failed or broke its contract |
| 503 | `upstream_unavailable`, `no_keys` | The circuit is open, or the pool is empty |
| 504 | `upstream_timeout` | Out of time |

Streams and pass-through mirror the upstream's status and headers instead. A stream that breaks midway is
cut off rather than ended cleanly, so that a client cannot mistake it for a complete response.

## Tools for AI agents

Agents reach operations through the [Model Context Protocol](https://modelcontextprotocol.io) (MCP), which
turns them into tools that a model can call. A call goes the same way as `/v1/route`: it is validated,
draws on the pool of keys and moves on when one of them is limited. The agent never sees a key.

Publish an operation by giving it a `tool`, and create a caller for the agent:

```bash
curl -sS -X PUT $LOOM/admin/v1/services/acme/operations/get-item -H "$ADMIN" -d '{
  "method": "GET",
  "path": "/v1/items/{id}",
  "request": {"path": {"properties": {"id": {"type": "integer", "minimum": 1, "description": "Number of the item"}}}},
  "response": {"projection": {"id": "/id", "title": "/name"}},
  "tool": {"description": "Looks up an item of the catalog. Use it before you quote a title."}
}' >/dev/null

export AGENT=$(curl -sS $LOOM/admin/v1/callers -H "$ADMIN" -d '{"name": "assistant", "role": "client", "services": ["acme"]}' | jq -r .token)
```

Then point an MCP client at `/mcp`. For Claude Code that is:

```sh
claude mcp add --transport http loom $LOOM/mcp --header "Authorization: Bearer $AGENT"
```

Or call the tool by hand:

```bash
curl -sS $LOOM/mcp -H "Authorization: Bearer $AGENT" \
  -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" -d '{
  "jsonrpc": "2.0", "id": 1, "method": "tools/call",
  "params": {"name": "acme__get-item", "arguments": {"id": 7}}
}' | jq .result
```

```json
{
  "content": [{"type": "text", "text": "{\"id\":\"7\",\"title\":\"Item 7\"}"}],
  "structuredContent": {"id": "7", "title": "Item 7"}
}
```

What makes for good tools:

- **Descriptions.** They are all a model has to go by, so say what the operation does and when to use it, and
  describe its parameters in the schemas. The `description` of the service helps agents to find the right
  tools among many.
- **Few tools.** Models choose worse the more tools they see; OpenAI
  [suggests](https://developers.openai.com/api/docs/guides/function-calling) fewer than 20. `/mcp` offers
  all that the caller may use, and `/mcp/{service}` those of one service.
- **Small results.** A `projection` saves tokens on every call. A result of more than 48 KiB is replaced by its
  beginning and the advice to ask for less, since agents do not show a model much more than that. Set
  `tool.max_result_bytes` to change it, up to 1 MiB.
- **Hints.** GET and HEAD are announced as read-only and everything else as destructive, which agents can go
  by when they decide whether to ask a person first. Override it with `tool.read_only` and `tool.destructive`.
- **One caller for each agent**, with the role `client`, the `services` it needs and a `rate_limit`. That way the
  logs tell agents apart, and one of them can be stopped without the others.

How operations become tools:

- A tool is called `service__operation`. Model APIs only take letters, digits, `_` and `-`, up to 64 of them,
  so an operation with a dot in its name cannot be one.
- The properties of `path`, `query`, `headers` and `body` become one flat list of arguments, which models fill in
  more reliably than nested objects. Where that is not possible, because a name occurs twice or a schema says
  more than which properties there are, the four are arguments themselves.
- A projection, or a response schema for an object, is published as well, and results then come with structured
  content that matches it.
- Whatever goes wrong with a call is told to the model in a result: which argument is invalid, what the
  upstream answered, or how many seconds to wait when every key is limited.
- Every request stands alone, so any replica can answer it. Tests cover the protocol versions from 2025-06-18 to
  2026-07-28. With the latter, an agent that disconnects cancels the request upstream.
- An `Idempotency-Key` header works as it does for `/v1/route`. Do not make it part of a client's fixed headers, or
  every later call is taken for a repetition of the first.

## Skill for coding agents

[`skills/loom-proxy`](skills/loom-proxy/SKILL.md) is an [Agent Skill](https://agentskills.io): instructions that a
coding agent loads when a task calls for them. It covers putting an API behind Loom, moving a project's calls over,
offering operations as tools and finding out why a call fails. It also tells the agent to keep your keys out of the
conversation.

Download [loom-proxy.zip](https://github.com/R-zin/Loom/raw/main/website/loom-proxy.zip), here or on the website, and
unpack it into `~/.claude/skills` for Claude Code, or into `~/.agents/skills` for Codex, GitHub Copilot, Gemini CLI and
OpenCode:

```sh
mkdir -p ~/.claude/skills && unzip loom-proxy.zip -d ~/.claude/skills
```

To share the skill with everyone who works on a project, unpack it into the project's own `.claude/skills` or
`.agents/skills` instead. Or have it put in place for every agent you use:

```sh
npx skills add R-zin/Loom
```

This runs an [installer by Vercel](https://github.com/vercel-labs/skills), which reports anonymous usage data unless you
set `DISABLE_TELEMETRY=1`.

Then tell your agent what you need, for example: "Set up Loom for this project and move our API calls over to it."

## Routing and rate limits

Set these in a service's `policy`:

| Field | Default | |
| --- | --- | --- |
| `strategy` | `round_robin` | or `weighted_round_robin` (uses each key's `weight`), `least_in_flight` |
| `rate_limit` | none | `{"requests": 100, "per": "1m", "burst": 10}` across all keys |
| `max_attempts` | 3 | tries that end in 5xx or network errors; moving off a limited key is free |
| `timeout`, `attempt_timeout` | `30s`, `timeout` | whole request, single try |
| `max_wait` | 0 | how long a request may queue for a key |
| `cooldown` | `default` 5s, `max` 1h | rest after a 429; `Retry-After` wins over `default` |
| `breaker` | 5 per key, 10 per endpoint, `open_for` 10s | consecutive failures before traffic stops |
| `hedge` | off | `{"delay": "300ms", "max": 1}` races a second key against a slow one |
| `disable_inline`, `allow_passthrough` | false | |

**Tell Loom the quotas if you know them.** Without them it learns a limit from the first 429, which it
hides from the caller. With them it paces each key and avoids the 429 altogether:

```bash
KEY=$(curl -sS $LOOM/admin/v1/services/acme/keys -H "$ADMIN" | jq -r '.keys[0].id')
curl -sS -X PATCH $LOOM/admin/v1/services/acme/keys/$KEY -H "$ADMIN" \
  -d '{"quota": {"rate_limit": {"requests": 4, "per": "10s", "burst": 1}, "max_in_flight": 8}}' | jq .quota
```

Pacing uses GCRA, a smooth token bucket. In any window it can let through `requests + burst`, so for a
provider with strict fixed windows choose the two so that their sum stays within the limit. An unset
`burst` is a tenth of `requests`.

Rotate a key in place with `POST …/keys/{id}/rotate` and `{"secret": "…"}`. Requests in flight finish
with the old secret. `…/disable` and `…/enable` take a key out and back.

## Access control

Every caller has its own token, belongs to one tenant and sees only that tenant's services. Tokens are
stored as hashes.

| Role | Scopes |
| --- | --- |
| `client` | `route:operation`, which includes tools |
| `agent` | `route:operation`, `route:inline` |
| `viewer` | `vault:read` |
| `operator` | `vault:read`, `vault:write` |
| `admin` | all of the above, `route:passthrough`, `callers:manage` |
| `platform_admin` | `platform:admin`: everything in every tenant, and re-encryption of the vault |

`scopes` adds single scopes to a role. `services` limits a caller to certain services, `rate_limit` caps its
request rate, and `expires_at` ends it. Nobody can create, change or take over a caller more powerful
than themselves. `vault:write` is a position of trust, because its holder can point a service, and so the
service's keys, at another host.

`LOOM_ADMIN_TOKEN` acts as a `platform_admin` for bootstrapping. Create a real one with it, then unset it.
Platform administrators choose the tenant with a header; a tenant comes into being on first use:

```bash
curl -sS $LOOM/admin/v1/callers -H "$ADMIN" -H "X-Loom-Tenant: globex" \
  -d '{"name": "globex-admin", "role": "admin", "expires_at": "2099-01-01T00:00:00Z"}' | jq 'del(.token)'
```

<details>
<summary>Admin endpoints</summary>

| | |
| --- | --- |
| `/admin/v1/me` | `GET` whose token this is, and what it permits |
| `/admin/v1/services` | `GET`, `POST` |
| `/admin/v1/services/{service}` | `GET`, `PUT`, `DELETE` |
| `/admin/v1/services/{service}/status` | `GET` live state of the pool |
| `/admin/v1/services/{service}/keys` | `GET`, `POST` |
| `/admin/v1/services/{service}/keys/{id}` | `GET`, `PATCH`, `DELETE` |
| `/admin/v1/services/{service}/keys/{id}/{rotate,enable,disable}` | `POST` |
| `/admin/v1/services/{service}/operations` | `GET` |
| `/admin/v1/services/{service}/operations/{operation}` | `GET`, `PUT`, `DELETE` |
| `/admin/v1/callers` | `GET`, `POST` |
| `/admin/v1/callers/{id}` | `GET`, `PUT`, `DELETE` |
| `/admin/v1/callers/{id}/rotate` | `POST` |
| `/admin/v1/vault/rewrap` | `POST` |

</details>

## Architecture

```mermaid
flowchart LR
  C[Client] -->|token| A[httpapi + auth<br>caller, scope, tenant]
  G[AI agent] -->|MCP, token| A
  W[Console] -->|token| A
  A --> P[proxy engine<br>retry, hedge, replay]
  P --> K[compiler + schema<br>validate, build]
  P --> B[balancer<br>pick a key]
  P --> E[egress<br>host and IP policy]
  E --> U[(Upstream APIs)]
  R[registry] --> V[vault<br>AES-256-GCM]
  R --> D[(SQLite or PostgreSQL)]
  P -. snapshot .-> R
```

| Package | Role |
| --- | --- |
| `internal/domain` | Types and their invariants; standard library only |
| `internal/vault`, `secret`, `redact` | Envelope encryption; a string type that cannot be printed; log scrubbing |
| `internal/storage`, `registry` | Repositories (memory, SQLite, PostgreSQL) and the logic on top |
| `internal/schema`, `compiler` | JSON Schema validation; descriptor + params → HTTP request, or a tool |
| `internal/balancer` | Strategies, GCRA, cooldowns, circuit breakers |
| `internal/proxy` | The request pipeline, streaming, idempotency |
| `internal/auth`, `egress`, `httpapi` | Callers and scopes; outbound policy; the HTTP surface and MCP |
| `internal/console` | The web console, as static files inside the binary |
| `internal/telemetry`, `app`, `config` | Metrics, traces and logs; wiring and lifecycle; settings |

Decisions behind it:

- **Encryption.** Each secret has its own data key, which is wrapped by a master key. Both ciphertexts are
  bound to the record they belong to, so swapping rows in the database breaks decryption. To rotate the
  master key, put the new one first in `LOOM_MASTER_KEYS`, keep the old one after a comma, restart, and
  `POST /admin/v1/vault/rewrap`. Then drop the old one.
- **The request path hardly touches the database.** The router works from an in-memory snapshot, which it renews
  once it is 5 seconds old, and keeps going through a database outage. Known callers stay valid for 5 minutes of
  an outage; after that Loom refuses them, since they may have been revoked.
- **Limits live in memory, per replica.** Quotas, cooldowns, breakers and idempotency records are not
  shared. With *n* replicas, give each key a quota of 1/*n* of the real one. Send a client's retries to the same
  replica if you rely on idempotency keys. Records last up to 24 hours within 64 MiB. A change made on one
  replica reaches the others within 5 seconds.
- **Outbound connections are checked twice**: the URL when it is configured and on every request, and the IP
  address when the socket connects. A name that is later pointed at an internal address is caught by the
  second check. Redirects are never followed, and proxy variables are ignored.

## Running in production

Loom needs one thing: `LOOM_MASTER_KEYS`, which `loom keygen` or `make env` creates. **Back it up apart
from the database.** Without it the stored keys cannot be recovered.

| Variable | Default | |
| --- | --- | --- |
| `LOOM_MASTER_KEYS` | required | `id:base64` of 32 bytes, comma-separated; the first one encrypts |
| `LOOM_ADMIN_TOKEN` | none | bootstrap administrator, at least 24 characters |
| `LOOM_DATABASE_URL` | `sqlite:loom.db` | or `postgres://…`, or `memory` |
| `LOOM_ADDR` | `:8080` | the API |
| `LOOM_CONSOLE` | `true` | serve the web console at `/console/` |
| `LOOM_OPS_ADDR` | `127.0.0.1:9090` | `/metrics`, without authentication; keep it private |
| `LOOM_EGRESS_HOSTS` | any public host | allowlist, such as `api.openai.com,*.example.com` |
| `LOOM_EGRESS_CIDRS` | none | non-public ranges to permit, such as `10.20.0.0/16` |
| `LOOM_EGRESS_ALLOW_HTTP` | `false` | permit upstreams without TLS |
| `LOOM_SHUTDOWN_DRAIN` | `3s` | keep serving after `/readyz` turns 503 |
| `LOOM_SHUTDOWN_TIMEOUT` | `25s` | then wait this long for requests in flight |
| `LOOM_MAX_BODY_BYTES` | `33554432` | |
| `LOOM_LOG_LEVEL`, `LOOM_LOG_FORMAT` | `info`, `json` | |

Any of them can be read from a file by adding `_FILE` to the name, which suits container secrets. Traces are
exported when `OTEL_EXPORTER_OTLP_ENDPOINT` is set.

- Loom speaks plain HTTP. Put a load balancer that terminates TLS in front, probe `/readyz` (and `/healthz` for
  liveness), and disable response buffering for streams.
- Set `LOOM_EGRESS_HOSTS`. Private, loopback, link-local and cloud metadata addresses are blocked either way.
- Allow at least drain + timeout before the platform kills the process; `docker-compose.yml` allows 40s.
- Use PostgreSQL for more than one replica.

## Development

```sh
make            # lint, test with the race detector, build into bin/
make up smoke   # start the stack and test it from the outside
make test-web   # test console, website and documentation in a browser; the Makefile says what this needs
make skill      # pack the skill for coding agents again after a change to it
make docs       # build the documentation into docs/public; docs-preview shows it while you write
go test ./test/e2e -run xxx -bench .
```

Tests run against PostgreSQL too if `LOOM_TEST_POSTGRES_URL` is set. `test/e2e` runs the real application
against `internal/mockupstream`, an API that limits each key and records every request that ignores a
`Retry-After`. It also runs the commands of the skill in `skills/loom-proxy`, except those that install or start Loom,
and compares the skill's reference with the code, so a change to the API may need one there too. The same goes for the
examples and the reference in the documentation.

As a reference point, the benchmarks above handle about 20,000 requests or 10,000 tool calls per second on
4 cores at 2.3 GHz, with the client, Loom and the fake upstream sharing the machine.

`website/` is the launch page: plain HTML, CSS and JavaScript without a build step. To see it, run
`python3 -m http.server -d website 8000`. Its animations follow a model of the key pool in `website/js/pool.js`, so
change that when the default policy changes. To publish it, import this repository on
[Vercel](https://vercel.com/new) and keep the settings it proposes: `vercel.json` says that only `website/` is
deployed.

`docs/content/` holds the documentation as Markdown files, and Hugo makes a website of them. A change that arrives on
`main` is published on GitHub Pages. For that, *Source* must be set to *GitHub Actions* once, in the repository's
settings under *Pages*. The workflows that GitHub suggests there are not needed: `docs.yml` does the publishing.

## License

Loom is licensed under the [Apache License 2.0](LICENSE). The fonts of the console, the website and the documentation,
Familjen Grotesk and Reddit Mono, are under the [SIL Open Font License 1.1](website/fonts/license.txt).
