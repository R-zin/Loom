---
title: Error codes
description: Every error that Loom answers with, its cause and its remedy.
weight: 70
keywords: [http status, error handling]
---
If Loom cannot do what you ask, it answers with an HTTP status from 400 on and this body:

```json
{
  "error": {
    "code": "validation_failed",
    "message": "the request is invalid",
    "details": [{"field": "path/id", "message": "got string, want integer"}],
    "request_id": "req_goa66obipbtw6fivmqdyan66dp"
  }
}
```

| Field | Meaning |
| --- | --- |
| `code` | One of the codes below. Only this field is meant for programs |
| `message` | The same for people. The wording may change |
| `details` | The fields that are wrong, if some are |
| `attempts` | The [tries](route-api.md#attempts), if Loom has asked the API |
| `request_id` | The ID to look for in the [log](../operate/monitoring.md#logs) |

An answer with HTTP status 200 is no error of Loom, even if the `status` in it is 404 or 500. That one comes from the API, and its reason is in `body`.

## When to try again

- **Wait and repeat** after `rate_limited`, `caller_rate_limited` and `upstream_unavailable`. If Loom knows how long it will take, the header `Retry-After` has the seconds.
- **Repeat if that can do no harm** after `upstream_timeout`, `upstream_unreachable` and `internal`. The API may have carried out the request all the same. With an [idempotency key](route-api.md#send-something-only-once), you are on the safe side.
- **Do not repeat** anything else unchanged. It would most likely fail again.

## The request is wrong

| HTTP | Code | Cause | What to do |
| --- | --- | --- | --- |
| 400 | `invalid_json` | The body is not JSON, has a field that Loom does not know, or a duration without a unit | Read the message. It says which |
| 400 | `invalid_body` | The body did not arrive completely within a minute | Send it again |
| 400 | `batch_unsupported` | One request to `/mcp` holds several messages | Send them one by one |
| 404 | `not_found` | There is no such endpoint, service, operation, key or caller in your tenant | Compare the name with the list |
| 409 | `conflict` | The name is taken, or somebody has changed the same thing at the same moment | Read it again, then change it |
| 413 | `body_too_large` | The body is larger than `max_request_bytes` in the policy, or than `LOOM_MAX_BODY_BYTES` | Send less, or raise the limit |
| 422 | `validation_failed` | A value does not fit. `details` names each field, such as `path/id` or `policy.timeout` | Correct these fields |
| 422 | `idempotency_mismatch` | The same idempotency key came with other parameters | Use a new key for each action |

## The caller may not

| HTTP | Code | Cause | What to do |
| --- | --- | --- | --- |
| 401 | `unauthorized` | The token is missing or wrong, or its caller is disabled or has expired | See [Loom answers `unauthorized`](../operate/troubleshooting.md#loom-answers-unauthorized) |
| 403 | `forbidden` | The caller lacks a [scope](roles.md#scopes), or the service is not in its list | Ask `GET /admin/v1/me` what the token permits |
| 403 | `service_disabled` | Somebody has disabled the service | Enable it, or ask who did it |
| 403 | `inline_disabled` | The service only accepts operations that are saved in Loom | Save the operation |
| 403 | `passthrough_disabled` | The policy lacks `allow_passthrough` | Describe an operation, or [allow it](../guides/passthrough.md) |
| 403 | `cross_origin` | A web page on another site has called `/mcp` | Call it from a program |

## A limit is reached

| HTTP | Code | Cause | What to do |
| --- | --- | --- | --- |
| 429 | `rate_limited` | Every key is at its limit, or rests after a 429 | Wait for `Retry-After`. If it happens often, set `max_wait`, or see [Loom answers `rate_limited` too early](../operate/troubleshooting.md#loom-answers-rate_limited-too-early) |
| 429 | `caller_rate_limited` | The caller has used up its own `rate_limit` | Wait for `Retry-After` |

## The API is the problem

| HTTP | Code | Cause | What to do |
| --- | --- | --- | --- |
| 502 | `credentials_rejected` | The API has answered 401 to every key | See [The API refuses a key that is right](../operate/troubleshooting.md#the-api-refuses-a-key-that-is-right) |
| 502 | `upstream_unreachable` | The connection failed or broke off | Check the `base_url`, and whether Loom can reach it |
| 502 | `egress_blocked` | The address is not one that Loom may connect to | See [Where Loom may connect to](../operate/security.md#where-loom-may-connect-to) |
| 502 | `response_mismatch` | A successful answer is not JSON, or does not fit the schema, although the operation has a `projection` or a `schema` | Compare the operation with a real answer |
| 502 | `response_too_large` | The answer is larger than `max_response_bytes` in the policy | Ask for less, or raise the limit |
| 503 | `no_keys` | The service has no key that is enabled and has not expired | Add a key, or enable one |
| 503 | `upstream_unavailable` | Every key pauses, because the API keeps failing or has refused them all | Look at the [state of the keys](key-states.md) |
| 504 | `upstream_timeout` | The API has not answered in time | Raise `timeout` in the policy, if the API needs that long |

## Loom is the problem

| HTTP | Code | Cause | What to do |
| --- | --- | --- | --- |
| 500 | `internal` | Something is wrong with Loom or its database | Look for the `request_id` in the log |
| 499 | `client_closed_request` | Your program hung up before there was an answer. Only the log and the metrics show it | Let it wait longer |
