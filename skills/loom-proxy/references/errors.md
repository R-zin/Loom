# Errors and what to do about them

An error of Loom's own has an HTTP status other than 200 and this body:

```json
{"error": {"code": "validation_failed", "message": "the request is invalid", "request_id": "req_…",
           "details": [{"field": "path/id", "message": "got string, want integer"}]}}
```

If `POST /v1/route` answers 200, the API has answered. A bad `status` in the body is then the API's own, and its reason is in
`body`: see [The API refuses the request](#the-api-refuses-the-request).

- [Codes](#codes)
- [The state of a key](#the-state-of-a-key)
- [The API refuses the request](#the-api-refuses-the-request)
- [Logs](#logs)

## Codes

| HTTP | Code | Cause | What to do |
| --- | --- | --- | --- |
| 400 | `invalid_json` | Not JSON, a field that Loom does not know, or a duration without a unit | The message says which |
| 400 | `invalid_body` | The body did not arrive completely within a minute | Send it again |
| 400 | `batch_unsupported` | Several JSON-RPC messages in one MCP request | Send them one by one |
| 401 | `unauthorized` | The token is missing, wrong or expired, or its caller is disabled | Check that the variable is set, without printing it |
| 403 | `forbidden` | The caller lacks the scope, or the service is not one of its `services` | See `GET /admin/v1/me`, then ask the user for a fitting caller |
| 403 | `inline_disabled` | The service only takes registered operations | Register the operation |
| 403 | `passthrough_disabled` | The policy does not have `allow_passthrough` | Prefer an operation; otherwise ask the user |
| 403 | `service_disabled` | Somebody has disabled the service | Ask before you enable it |
| 403 | `cross_origin` | A web page of another site called `/mcp` | Call it from a program |
| 404 | `not_found` | No such endpoint, service, operation, key or caller in the token's tenant | List what there is and compare the names |
| 409 | `conflict` | The name or label is taken, or somebody changed it at the same moment | Read it, then change it with `PUT` or `PATCH` |
| 413 | `body_too_large` | More than the policy's `max_request_bytes`, or `LOOM_MAX_BODY_BYTES` | Send less, or raise the limit |
| 422 | `validation_failed` | `details` names every field that is wrong: `path/id`, `body/title`, `policy.timeout` | Correct these |
| 422 | `idempotency_mismatch` | An `Idempotency-Key` came again with other parameters | Use a new one for every action |
| 429 | `rate_limited` | Every key is at its limit or rests after a 429 | Wait for `Retry-After`; if it happens often, see below |
| 429 | `caller_rate_limited` | The caller's own `rate_limit` | Wait for `Retry-After` |
| 499 | `client_closed_request` | The client hung up first; only seen in logs | Give the client a longer timeout |
| 500 | `internal` | Loom or its database has a problem | Look for the `request_id` in the logs |
| 502 | `credentials_rejected` | The API answered 401 to every key | See `auth_rejected` below |
| 502 | `egress_blocked` | The host has an address that is not public | Check `base_url`. For an internal service, ask about `LOOM_EGRESS_CIDRS` |
| 502 | `response_mismatch` | A 2xx answer was not JSON, or does not match the response `schema` | Compare the schema with a real answer |
| 502 | `response_too_large` | More than the policy's `max_response_bytes` | Ask the API for less, or raise the limit |
| 502 | `upstream_unreachable` | No connection, or it broke | Check `base_url`, and that Loom's host can reach it |
| 503 | `no_keys` | The service has no key that is enabled and not expired | Add or enable one. `auth` type `none` needs one too, without a `secret` |
| 503 | `upstream_unavailable` | Every key rests, after failures of the API **or because it refused them** | Look at the state of the keys |
| 504 | `upstream_timeout` | No answer in time | Raise `timeout` in the service's policy; the one of an operation can only shorten it |

`rate_limited` again and again means that the pool is too small for the traffic. In this order: let peaks queue with
`policy.max_wait`; set quotas that fit the provider's limits, with a `burst` that fits the peaks; ask the provider for
more; add keys, if the provider counts per key.

## The state of a key

`GET /admin/v1/services/{service}/status` shows every key at this moment: `label`, `key_id`, `state`, `until`, `in_flight`,
`health` (0 to 1, how its last requests went) and `headroom` (0 to 1, how much of its burst is left).

| State | Meaning |
| --- | --- |
| `ready` | Takes requests |
| `throttled` | Loom holds it back to stay within its quota. That is normal under load |
| `busy` | It has `max_in_flight` requests under way |
| `rate_limited` | The API refused it with a 429, a 402, or a 403 with rate-limit headers. It rests until `until` |
| `quota_exhausted` | The API announced in its headers that nothing is left |
| `unavailable` | The API answered 5xx with a `Retry-After` |
| `circuit_open` | Too many failures in a row. One request at a time tries again from `until` on |
| `auth_rejected` | The API answered 401 three times in a row. The key rests for 5 minutes |
| `disabled` | Somebody has taken it out |
| `expired` | Its `expires_at` has passed |

**After `auth_rejected`**, compare the service's `auth` with the API's documentation, and check that the key is meant for this
environment (a test key, for example). Correcting `auth` does not end the rest: until it is over, calls still fail with
`upstream_unavailable`, as if the correction had not helped. `POST …/keys/{id}/rotate` with the same or a new `secret` ends it
at once.

## The API refuses the request

`attempts` lists every try with the `status` of the API and an `outcome`. `success` there means that the key worked, so it
also stands next to a 404. If a call fails through Loom but works without it, compare these:

- **The URL.** It is `base_url`, then `path`. Is a `/v2` missing, or there twice?
- **Lists.** Loom sends `tag=a&tag=b`. Some APIs want `tag=a,b`: declare a string.
- **Headers.** Loom sends `Accept: application/json` and `User-Agent: loom` unless the operation or the key has others. Does
  the API want a version header? It goes into the `headers` of every key.
- **Missing values.** A `default` in a schema is not sent.

## Logs

Loom logs to standard output: `docker compose logs loom | grep req_…` finds a call by its `request_id`. A line that says
`upstream attempt failed` has the reason in `error`. Query strings, headers, bodies and keys are never logged.
