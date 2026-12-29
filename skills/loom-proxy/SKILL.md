---
name: loom-proxy
description: "Work with Loom, the self-hosted API router and key-pool proxy (github.com/R-zin/Loom). Covers putting a third-party API behind Loom, pooling several API keys, describing operations with JSON Schema or from an OpenAPI file, calling them from code through POST /v1/route, offering them to AI agents as MCP tools, running Loom, and finding out why a call fails. Use it whenever a task mentions Loom as a proxy, gateway or router, LOOM_ variables such as LOOM_ADMIN_TOKEN, /v1/route, /admin/v1, or tools named service__operation, and also when a project that has Loom needs a new external API, more keys, or relief from 429 errors. Not for Loom screen recordings (loom.com) or Java's Project Loom."
license: Apache-2.0
compatibility: Needs network access to a running Loom. The shell examples use curl and jq.
metadata:
  source: https://github.com/R-zin/Loom/tree/main/skills/loom-proxy
---

# Working with Loom

Loom stands between code and third-party APIs. It keeps the providers' API keys, checks each request against a schema,
picks a key that is not rate limited, signs the request and sends it. Code that calls Loom holds no provider's key, only
a token of its own.

- A **service** is an external API: its base URL, how it takes a key, and a routing policy.
- A **key** is one credential of a service. All keys of a service form its pool.
- An **operation** is one request that a service offers: method, path, and JSON Schemas for what may be sent.
- A **caller** is whoever uses Loom: a token with a role, limited to certain services.

`/admin/v1` manages these four, `POST /v1/route` calls an operation, and `/mcp` offers operations to AI agents as tools.

Read these when you get there:

| File | When |
| --- | --- |
| [references/operations.md](references/operations.md) | before you describe operations, convert an OpenAPI file or publish tools |
| [references/api.md](references/api.md) | to look up an endpoint, a field, its default or a role |
| [references/errors.md](references/errors.md) | when Loom answers with an error code, or a key is not `ready` |
| [references/running.md](references/running.md) | to start Loom, configure it or take it to production |

## Keep secrets out of the conversation

What you print ends up in a transcript. So never print a `.env` file, a token or a provider's key, and do not ask the
user to paste one. Ask them to put it into a file that git ignores. From there it goes straight into a request, as in the
commands below. Loom never returns a stored key either, only the last four characters of a long one as its `hint`.

`LOOM_ADMIN_TOKEN` may do anything. For regular work, suggest that the user creates a caller for you that expires: the
role `operator` manages services, keys and operations, and `admin` also creates callers and calls operations.

Ask before you delete something, allow pass-through, change a `LOOM_EGRESS_` setting or let a caller do more than its
task needs. Each of these gives up a protection that the user may count on.

## Connect

Look for Loom's address and a token in the project's environment files, or ask. If there is no Loom yet, start one with
[references/running.md](references/running.md). The examples use `LOOM_URL` (such as `http://127.0.0.1:8080`),
`LOOM_ADMIN_TOKEN` (a token that may change services) and `LOOM_TOKEN` (the application's own).

```bash
grep -o '^[A-Z0-9_]*=' .env  # the names that are set, without their values
set -a; . ./.env; set +a
admin() { curl -sS -H "Authorization: Bearer $LOOM_ADMIN_TOKEN" "$@"; }
curl -sS "$LOOM_URL/readyz"
admin "$LOOM_URL/admin/v1/me" | jq -c '{name, role, scopes, services}'
admin "$LOOM_URL/admin/v1/services" | jq -c '.services[] | {name, base_url}'
```

You probably get a fresh shell for every command, so load the variables and define `admin` again each time.
`/admin/v1/me` tells for any token what it permits. The token of a `client` cannot list services or operations: a 403
there is no fault.

## Put an API behind Loom

Take paths, parameters, authentication and limits from the API's documentation instead of guessing them, and describe
only the operations that the project uses. Make sure that git ignores the file with the secrets. Then adapt this:

```bash
set -a; . ./.env; set +a  # the user has put ACME_KEY_1 and ACME_KEY_2 there
admin() { curl -sS -H "Authorization: Bearer $LOOM_ADMIN_TOKEN" "$@"; }

admin "$LOOM_URL/admin/v1/services" -d '{
  "name": "acme",
  "description": "Product catalog",
  "base_url": "https://api.acme.example",
  "auth": {"type": "bearer"},
  "policy": {"timeout": "20s", "max_wait": "5s"}
}' | jq -c '{name, base_url, error}'

for name in ACME_KEY_1 ACME_KEY_2; do
  jq -n --arg name "$name" '{label: $name, secret: env[$name], quota: {rate_limit: {requests: 50, per: "1m", burst: 50}}}' |
    admin "$LOOM_URL/admin/v1/services/acme/keys" -d @- | jq -c '{label, hint, status, error}'
done

admin -X PUT "$LOOM_URL/admin/v1/services/acme/operations/get-item" -d '{
  "method": "GET",
  "path": "/v1/items/{id}",
  "request": {
    "path": {"properties": {"id": {"type": "integer", "minimum": 1}}},
    "query": {
      "type": "object", "additionalProperties": false,
      "properties": {"tag": {"type": "array", "items": {"type": "string"}}}
    }
  },
  "response": {"projection": {"id": "/id", "title": "/name"}}
}' | jq -c '{name, error}'

# A token is shown only once, so it goes straight to where the application reads it.
admin "$LOOM_URL/admin/v1/callers" -d '{"name": "web-app", "role": "client", "services": ["acme"]}' |
  jq -r '.token // halt_error | "\nLOOM_TOKEN=\(.)"' >> .env
```

Then call the operation with the new token, to see that all of it fits together:

```bash
set -a; . ./.env; set +a
curl -sS "$LOOM_URL/v1/route" -H "Authorization: Bearer $LOOM_TOKEN" \
  -d '{"service": "acme", "operation": "get-item", "params": {"path": {"id": 7}}}' | jq -c '{status, body, attempts, error}'
```

**How the API takes its key** goes into `auth`:

| The API wants | `auth` |
| --- | --- |
| `Authorization: Bearer KEY` | `{"type": "bearer"}`, the default |
| `X-Api-Key: KEY` | `{"type": "header", "name": "X-Api-Key"}` |
| `Authorization: Token KEY` | `{"type": "header", "name": "Authorization", "prefix": "Token "}` |
| `?api_key=KEY` | `{"type": "query", "name": "api_key"}` |
| user name and password | `{"type": "basic"}`, and the secret is `user:password` |
| nothing | `{"type": "none"}`, and the service still needs one key: a `label` without a `secret` |

**A header that the API wants every time**, such as its version, goes into the `headers` of each key, next to `label` and
`secret`: `"headers": {"Acme-Version": "2026-01-01"}`. Operations have no fixed headers.

**Quotas.** If you know the provider's limit, set it: Loom then paces the keys instead of running into it. `burst` requests
may go at once, all others are spread evenly, and no window sees more than `requests + burst`. So 100 per minute is
`{"requests": 50, "per": "1m", "burst": 50}` for traffic in peaks, or 90 and 10 for a steady job. If every key is at its
limit, a call waits for up to `policy.max_wait`, by default not at all, and then fails with `rate_limited`. Without a
quota, Loom learns from the first 429.

More keys add capacity only if the provider counts per key. If it counts per account, set `policy.rate_limit`, which holds
across all keys. Using several accounts to get around a limit can break a provider's terms; tell the user if it comes to
that.

**Keep these commands** as a script in the project. It holds no secrets, can be reviewed, and sets up the next Loom. What
exists already is answered with `conflict`.

## Call it from code

```json route
{"service": "acme", "operation": "get-item", "params": {"path": {"id": 7}, "query": {"tag": ["new"]}}}
```

goes to `POST /v1/route` with the header `Authorization: Bearer $LOOM_TOKEN`. `params` has up to four parts, `path`,
`query`, `headers` and `body`; a part that the operation does not describe is refused. The answer looks like this:

```json
{"status": 200, "body": {"id": "7", "title": "Item 7"}, "headers": {}, "attempts": [], "request_id": "req_…"}
```

- **HTTP 200 means that the API answered, not that it succeeded.** Its own status is in `status`: a missing item arrives as
  HTTP 200 with `"status": 404`. Check both.
- **Any other HTTP status is an error of Loom's**, `{"error": {"code", "message", "details", "request_id"}}`. Branch on
  `code` and log `request_id`.
- **Do not add retries for 5xx and 429 of the API.** Loom has already moved to another key and repeated what is safe to
  repeat. When Loom itself answers 429 or 503, wait for as long as `Retry-After` says.
- **POST and PATCH are not repeated** once the API may have acted on them. An `Idempotency-Key` header, new for every
  action, changes that: Loom passes it on, repeats the request after a failure, and answers a second call with the same key
  from memory. Use it only if the API honors that header or a repetition does no harm.
- **Wait longer than Loom does.** A service's `timeout` is 30 seconds unless its policy says otherwise.
- **Call from the server.** The token is a secret, and Loom sends no CORS headers.
- **For server-sent events** add `"stream": true`. The answer is then the API's own, status and all, and not wrapped.

**To move existing code over**, find every direct call to the API, register these operations and no others, replace the
calls, and compare one answer of each with what the code got before. If the code used to wait and try again after a 429,
remove that and make `policy.max_wait` as long. Then tell the user that the application no longer needs the provider's key.

An SDK of the provider can stay if it takes a base URL and sends its key as a bearer token: give it
`$LOOM_URL/v1/proxy/acme` and the Loom token. This is pass-through, where Loom validates nothing. So it takes the user's
consent, `"allow_passthrough": true` in the policy and a caller with the scope `route:passthrough`.

## Offer it to AI agents

Add `"tool": {"description": "Looks up an item of the catalog. Use it before you quote a title."}` to an operation, and
create one caller for each agent, with the role `client` and the `services` it needs. The agent's MCP client then connects
to `$LOOM_URL/mcp`, or to `$LOOM_URL/mcp/acme` for one service, over streamable HTTP with the caller's token as bearer
token. The operation above becomes the tool `acme__get-item`. In Claude Code:

```sh
claude mcp add --transport http loom "$LOOM_URL/mcp" --header "Authorization: Bearer $AGENT_TOKEN"
```

## When a call fails

Read `error.code` and `error.details`, which names the field that is wrong. Then look at the pool, which tells for every
key whether it is `ready` or what it waits for:

```bash
set -a; . ./.env; set +a
curl -sS "$LOOM_URL/admin/v1/services/acme/status" -H "Authorization: Bearer $LOOM_ADMIN_TOKEN" |
  jq -c '.keys[] | {label, state, until}'
```

| Code | Usual cause |
| --- | --- |
| `not_found` | The name of the service or operation is wrong, or it belongs to another tenant |
| `forbidden` | The caller's role or its list of `services` |
| `rate_limited` | Every key is at its limit: raise `policy.max_wait`, `burst`, or the number of keys |
| `credentials_rejected` | The API answered 401 to every key: compare `auth` with its documentation, then rotate the key |
| `upstream_unavailable` | The API keeps failing. Or, if `state` is `auth_rejected`, it has refused every key three times |
| `no_keys` | No key is enabled |

A key that is `auth_rejected` rests for 5 minutes, **even if you have corrected `auth` by then**. Rotating it, to the same
secret if that was right, makes it ready at once. This is also how to replace a key that has expired or leaked:

```bash
set -a; . ./.env; set +a  # the user has put the new key there
admin() { curl -sS -H "Authorization: Bearer $LOOM_ADMIN_TOKEN" "$@"; }
id=$(admin "$LOOM_URL/admin/v1/services/acme/keys" | jq -r '.keys[] | select(.label == "ACME_KEY_1").id')
jq -n '{secret: env.ACME_KEY_1}' | admin "$LOOM_URL/admin/v1/services/acme/keys/$id/rotate" -d @- |
  jq -c '{label, hint, secret_version, error}'
```

[references/errors.md](references/errors.md) has all codes and states.

## Easy to get wrong

- **`PUT` replaces everything.** What you leave out goes back to its default, without a warning. A service cannot be sent
  back as `GET` returned it either, because `PUT` refuses the read-only fields. To change one setting:

  ```bash
  set -a; . ./.env; set +a
  admin() { curl -sS -H "Authorization: Bearer $LOOM_ADMIN_TOKEN" "$@"; }
  admin "$LOOM_URL/admin/v1/services/acme" | jq '{description, base_url, auth, policy, status} | .policy.max_attempts = 2' |
    admin -X PUT "$LOOM_URL/admin/v1/services/acme" -d @- | jq -c '{policy, error}'
  ```

- Durations are strings: `"30s"`, `"5m"`. Unknown fields are refused with `invalid_json`, which catches typing errors.
- `default` in a schema is not filled in. Send the value, or leave it to the API.
- Without `"additionalProperties": false` a misspelled parameter passes validation and reaches the API.
- An array in `query` becomes a repeated parameter, `tag=a&tag=b`. If the API wants `tag=a,b`, declare a string.
- Loom refuses upstreams with private addresses or plain HTTP. That protects internal systems: change it only for a
  service that is meant to be internal, and only with the user's consent.
- Limits, cooldowns and stored answers live in each process. With *n* replicas, give each key 1/*n* of its quota.
