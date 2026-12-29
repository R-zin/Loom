# Endpoints and fields

Every request has the header `Authorization: Bearer TOKEN` and a JSON body, if any. Unknown fields are refused. Times are
RFC 3339, durations are strings such as `"250ms"`, `"30s"` or `"5m"`.

- [Endpoints](#endpoints)
- [Service](#service)
- [Policy](#policy)
- [Key](#key)
- [Caller](#caller)
- [Calls](#calls)

## Endpoints

| Path | Methods |
| --- | --- |
| `/admin/v1/me` | `GET`: whose token this is and what it permits; works with any token |
| `/admin/v1/services` | `GET`, `POST` |
| `/admin/v1/services/{service}` | `GET`, `PUT`, `DELETE`, which also deletes its keys and operations |
| `/admin/v1/services/{service}/status` | `GET`: every key's state at this moment |
| `/admin/v1/services/{service}/keys` | `GET`, `POST` |
| `/admin/v1/services/{service}/keys/{id}` | `GET`, `PATCH`, `DELETE` |
| `/admin/v1/services/{service}/keys/{id}/rotate` | `POST` a new `secret`, and `headers` if they change too |
| `/admin/v1/services/{service}/keys/{id}/disable` | `POST` without a body |
| `/admin/v1/services/{service}/keys/{id}/enable` | `POST` without a body |
| `/admin/v1/services/{service}/operations` | `GET` |
| `/admin/v1/services/{service}/operations/{operation}` | `GET`, `PUT` (creates or replaces), `DELETE` |
| `/admin/v1/callers` | `GET`, `POST` |
| `/admin/v1/callers/{id}` | `GET`, `PUT`, `DELETE` |
| `/admin/v1/callers/{id}/rotate` | `POST` without a body; the old token ends at once |
| `/admin/v1/vault/rewrap` | `POST`: encrypts all keys with the newest master key |
| `/v1/route` | `POST`: calls an operation |
| `/v1/proxy/{service}/{path}` | `GET`, `HEAD`, `POST`, `PUT`, `PATCH`, `DELETE`: pass-through |
| `/mcp`, `/mcp/{service}` | the Model Context Protocol |
| `/healthz`, `/readyz` | `GET`, without a token |
| `/console/` | the web console |

Lists come wrapped: `{"services": […]}`, `{"keys": […]}`, `{"operations": […]}`, `{"callers": […]}`. Keys and callers are
addressed by `id`, services and operations by name. Creating something that exists is a 409 `conflict`. Changes apply
at once, and on other replicas within 5 seconds.

Services belong to a tenant, which is that of the token. With the scope `platform:admin`, the header
`X-Loom-Tenant: NAME` selects another one, which comes into being on first use.

## Service

```json service
{
  "name": "acme",
  "description": "Product catalog",
  "base_url": "https://api.acme.example/v2",
  "auth": {"type": "header", "name": "X-Api-Key", "prefix": ""},
  "policy": {},
  "status": "active"
}
```

| Field | |
| --- | --- |
| `name` | up to 63 lowercase letters, digits, `.`, `_` and `-`, starting with a letter or digit; cannot be changed |
| `description` | up to 1024 bytes; also introduces the service to AI agents |
| `base_url` | `https`, without a query. Its path is put in front of every operation's |
| `auth` | `type` is `bearer` (default), `header` (with `name` and maybe `prefix`), `query` (with `name`), `basic` or `none` |
| `policy` | see below |
| `status` | `active` (default) or `disabled` |

## Policy

These are the defaults. Give only what should differ:

```json policy
{
  "strategy": "round_robin",
  "rate_limit": null,
  "max_attempts": 3,
  "timeout": "30s",
  "attempt_timeout": "30s",
  "max_wait": "0s",
  "cooldown": {"default": "5s", "max": "1h", "auth_failures": 3, "auth_quarantine": "5m"},
  "breaker": {"key_failures": 5, "endpoint_failures": 10, "open_for": "10s", "max_open_for": "5m"},
  "hedge": {"delay": "0s", "max": 0},
  "max_request_bytes": 4194304,
  "max_response_bytes": 16777216,
  "disable_inline": false,
  "allow_passthrough": false
}
```

| Field | |
| --- | --- |
| `strategy` | `round_robin`, `weighted_round_robin` (by the `weight` of the keys) or `least_in_flight` |
| `rate_limit` | a limit across all keys, such as `{"requests": 600, "per": "1m", "burst": 20}`, for an API that counts per account. Without `burst`, it is a tenth of `requests` |
| `max_attempts` | tries that end in a 5xx or a network error, up to 10. Changing keys after a 429 or 401 does not count |
| `timeout` | for the whole request, up to 30 minutes |
| `attempt_timeout` | for a single try; follows `timeout` if it is not set |
| `max_wait` | how long a request may queue until a key is free, up to 5 minutes. It counts towards `timeout` |
| `cooldown` | how long a key rests after a 429 without `Retry-After` (doubling from `default` to `max`), and after `auth_failures` times 401 (`auth_quarantine`) |
| `breaker` | after so many failures in a row, a key or the whole endpoint gets no requests for `open_for`, doubling up to `max_open_for` |
| `hedge` | with `{"delay": "300ms"}`, a second key is asked if the first has not answered by then. Only for requests that may be repeated. `max` allows up to 3 more |
| `max_request_bytes`, `max_response_bytes` | larger bodies are refused |
| `disable_inline` | refuses calls that bring a schema of their own |
| `allow_passthrough` | allows `/v1/proxy/{service}/{path}` |

## Key

```json key
{
  "label": "primary",
  "secret": "…",
  "headers": {"Acme-Version": "2026-01-01"},
  "weight": 1,
  "quota": {"rate_limit": {"requests": 90, "per": "1m", "burst": 10}, "max_in_flight": 8},
  "status": "active",
  "expires_at": "2099-01-01T00:00:00Z"
}
```

| Field | |
| --- | --- |
| `label` | required, and unique within the service |
| `secret` | required unless `auth` is `none`; `user:password` for `basic`. Changed by `rotate` only |
| `headers` | up to 16 more headers that are sent with this key. They are stored like secrets and not shown again |
| `auth`, `base_url` | override the service's for this key, for example for another region |
| `weight` | 1 to 1000, used by `weighted_round_robin` |
| `quota` | what the provider grants this key: `rate_limit` and `max_in_flight` |
| `status`, `expires_at` | an expired or `disabled` key gets no requests |

`PATCH` takes all of these but `secret` and `headers`, and leaves alone what is not given or `null`. So an `expires_at` can
be moved but not removed. A `quota` is replaced as a whole. Rotation keeps the key's ID, quota and weight, and requests
under way finish with the old secret.

In answers, `hint` is the end of the secret, `header_names` lists the names of `headers`, and `secret_version` counts the
rotations.

## Caller

```json caller
{
  "name": "web-app",
  "role": "client",
  "scopes": [],
  "services": ["acme"],
  "rate_limit": {"requests": 100, "per": "1s", "burst": 50},
  "status": "active",
  "expires_at": "2099-01-01T00:00:00Z"
}
```

The answer to `POST` and to `rotate` holds the `token`, this once. `services` limits a caller to these; without it, it may
use all of its tenant. `PUT` replaces all of it except name and token. Nobody can create or change a caller that may do
more than they may themselves.

| Role | Scopes | For |
| --- | --- | --- |
| `client` | `route:operation` | applications, and AI agents that use tools |
| `agent` | `route:operation`, `route:inline` | programs that bring schemas of their own |
| `viewer` | `vault:read` | seeing services, operations, and keys without secrets |
| `operator` | `vault:read`, `vault:write` | managing them. Whoever may do that can point a service, and its keys, at another host |
| `admin` | `vault:read`, `vault:write`, `callers:manage`, `route:operation`, `route:inline`, `route:passthrough` | managing a tenant |
| `platform_admin` | `platform:admin`, which includes all others | everything, in every tenant |

`scopes` adds single scopes to a role, such as `route:passthrough` for a `client`.

## Calls

```json route
{
  "service": "acme",
  "operation": "get-item",
  "params": {"path": {"id": 7}, "query": {"tag": ["new"]}},
  "timeout": "5s",
  "idempotency_key": "order-42",
  "stream": false
}
```

- `operation` names a registered one. Instead of it, `schema` can hold a whole operation (without `tool`), if the caller
  has `route:inline` and the policy does not forbid it.
- `timeout` can only shorten the configured one.
- `idempotency_key` is the same as the header `Idempotency-Key`. An answer is remembered for up to 24 hours, unless it was
  a 5xx or an error, per caller and process. A repeated call then gets it with `"replayed": true`. The same key with
  different parameters is a 422 `idempotency_mismatch`.
- `stream` passes on the API's status, headers and body as they arrive. The operation must not have a `projection` or
  response `schema`.

| In the answer | |
| --- | --- |
| `status`, `headers` | of the API; `status` is also in the header `X-Loom-Upstream-Status` |
| `body` | JSON as it is, other text as a string |
| `body_base64` | instead of `body`, if the answer is binary |
| `attempts` | each try with `key_id`, `status`, `outcome` and `duration_ms`; `hedged` if it raced another |
| `request_id` | to find the call in the logs. It is taken from `X-Request-ID` if the request has one |
| `replayed` | the answer comes from memory |
| `service`, `operation`, `duration_ms` | what was called, and how long it took |

Streams and pass-through have no such wrapper. There, the header `X-Loom-Upstream-Status` is present if the answer comes
from the API, and missing if it is an error of Loom's.
