# Loom

Loom is a schema-driven API router and key-pool proxy, written in Go. You register third-party
services and a pool of API keys for each. Clients then send a service name, an operation and
parameters. Loom validates the parameters against JSON Schema, builds the request, picks a key that is
not rate limited, signs it and sends it. A 429 on one key moves the request to another key instead of
failing the caller, and no client needs an SDK or sees a provider's key.

- [Quickstart](#quickstart)
- [Describing operations](#describing-operations)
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

## Describing operations

An operation is a method, a path template and up to four JSON Schemas (draft 2020-12 unless `$schema`
says otherwise). Register it under a name, or send it inline with the request, which suits agents that
work from tool descriptors.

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
- `"content_type": "application/x-www-form-urlencoded"` in `request` sends the body as a form.
- `"idempotent": true` permits retries and hedging of a POST. By default only GET, HEAD, PUT and
  DELETE are repeated once the upstream may have acted on them. A 429 is always safe to retry.

### Responses

`POST /v1/route` answers **200 whenever the upstream gave an answer, even a 4xx or 5xx**, and puts the
upstream's status in `status` and in the `X-Loom-Upstream-Status` header. Any other status is an error of
Loom's own, which includes the case that every key was rate limited or rejected:

```json
{"error": {"code": "validation_failed", "message": "the request is invalid", "request_id": "req_…",
           "details": [{"field": "params.path/id", "message": "…"}]}}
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
| `client` | `route:operation` |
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
| `internal/schema`, `compiler` | JSON Schema validation; descriptor + params → HTTP request |
| `internal/balancer` | Strategies, GCRA, cooldowns, circuit breakers |
| `internal/proxy` | The request pipeline, streaming, idempotency |
| `internal/auth`, `egress`, `httpapi` | Callers and scopes; outbound policy; the HTTP surface |
| `internal/telemetry`, `app`, `config` | Metrics, traces and logs; wiring and lifecycle; settings |

Decisions behind it:

- **Encryption.** Each secret has its own data key, which is wrapped by a master key. Both ciphertexts are
  bound to the record they belong to, so swapping rows in the database breaks decryption. To rotate the
  master key, put the new one first in `LOOM_MASTER_KEYS`, keep the old one after a comma, restart, and
  `POST /admin/v1/vault/rewrap`. Then drop the old one.
- **The request path does not wait for the database.** The router works from an in-memory snapshot, refreshed
  every 5 seconds, and keeps going through a database outage. Known callers stay valid for 5 minutes of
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
go test ./test/e2e -run xxx -bench Route
```

Tests run against PostgreSQL too if `LOOM_TEST_POSTGRES_URL` is set. `test/e2e` runs the real application
against `internal/mockupstream`, an API that limits each key and records every request that ignores a
`Retry-After`.

As a reference point, the benchmark above handles about 20,000 requests per second on 4 cores at 2.3 GHz,
with the client, Loom and the fake upstream sharing the machine.
