---
title: Metrics, logs and traces
description: The names and labels of everything that Loom reports about itself.
weight: 100
keywords: [prometheus, opentelemetry, labels]
---
[Monitoring](../operate/monitoring.md) shows what to do with these: queries, alerts, and how to follow a request. This page lists them all.

## Metrics

They are at `/metrics` of the address in `LOOM_OPS_ADDR`, in the format of Prometheus.

| Metric | Type | Labels | Counts or measures |
| --- | --- | --- | --- |
| `loom_requests_total` | counter | `service`, `operation`, `code` | requests from callers |
| `loom_request_duration_seconds` | histogram | `service` | how long Loom took to answer them. Streams: until the first byte |
| `loom_upstream_attempts_total` | counter | `service`, `outcome` | tries at the API |
| `loom_upstream_duration_seconds` | histogram | `service` | how long the API took for each. Streams: until the headers |
| `loom_upstream_rate_limited_total` | counter | `service`, `key_id` | how often the API has refused a key because of a limit |
| `loom_cooldowns_total` | counter | `service`, `scope`, `reason` | how often a key or an address was taken out |
| `loom_hedged_attempts_total` | counter | `service` | tries that Loom has started because the first one was slow |
| `loom_idempotent_replays_total` | counter | `service` | requests that Loom has answered from memory |
| `loom_keys` | gauge | `service`, `state` | keys in each [state](key-states.md). `ready` is always there, even if it is 0 |
| `loom_in_flight` | gauge | `service` | requests to the API that are under way |

| Label | Values |
| --- | --- |
| `service` | the tenant and the service, as in `default/acme`, or `unknown` |
| `operation` | the name of the operation, `inline`, `passthrough` or `unknown` |
| `code` | the HTTP status of Loom's answer. For streams and pass-through, that is the status of the API. For tools, it is what `/v1/route` would have answered |
| `outcome` | `success`, `rate_limited`, `auth_failed`, `failure` or `canceled` |
| `scope` | `key` or `endpoint`, which is an address |
| `reason` | the state that followed: `rate_limited`, `quota_exhausted`, `unavailable`, `auth_rejected` or `circuit_open` |

- Requests that are refused before Loom has looked at them are not counted, such as those without a valid token.
- `loom_keys` and `loom_in_flight` only have services that have been used since the start. A service that you delete stays in them until somebody calls it once more or Loom restarts, and so does an alert about its keys.
- There are also the usual metrics of a Go program, which begin with `go_` and `process_`.

## Logs

Every line has `time`, `level` and `msg`. Lines that belong to a request also have `request_id`, `trace_id`, `span_id` and, after sign-in, `caller_id`.

| `msg` | Level | More fields |
| --- | --- | --- |
| `request` | `INFO`, or `DEBUG` for health checks and the console | `method`, `path`, `status`, `bytes`, `duration_ms` |
| `tool call` | `INFO`, or `ERROR` from 500 on | `service`, `operation`, `status`, `duration_ms`, and one of `upstream_status`, `code` and `error` |
| `admin change` | `INFO` | `audit`, `tenant`, `action`, `service`, `key_id`, `operation`, `target_caller` |
| `upstream attempt failed` | `WARN` | `service`, `key_id`, `outcome`, `status`, `duration_ms`, `error` |
| `taken out of rotation` | `WARN` | `service`, `scope`, `key_id`, `endpoint`, `reason`, `for` |
| `stream interrupted` | `WARN` | `service`, `error` |
| `tool left out`, `tools left out` | `WARN` | `service`, `operation`, `error` |
| `using stale configuration` | `WARN` | `service`, `error` |
| `using a stale list of services` | `WARN` | `error` |
| `database unavailable, using a stale caller record` | `WARN` | `caller_id`, `error` |
| `request failed` | `ERROR` | `error` |
| `readiness check failed` | `ERROR` | `error` |
| `panic` | `ERROR` | `value`, `stack`. This is a bug in Loom. Please [report it](https://github.com/R-zin/Loom/issues) |
| `listening`, `shutting down`, `stopped` | `INFO` | at the start and the end |
| `LOOM_ADMIN_TOKEN is not set; only registered callers can sign in` | `INFO` | |

Secrets, tokens, headers, bodies and query strings are not in the log.

## Traces

Loom sends traces if `OTEL_EXPORTER_OTLP_ENDPOINT` is set. The name of the service is `loom`.

| Span | Attributes |
| --- | --- |
| the request, named by its method and path | `loom.request_id` |
| `upstream` and the service, once for each try at the API | `loom.service`, `loom.key_id`, `loom.hedged`, `loom.outcome`, `http.response.status_code` |

A `traceparent` header from the caller is continued, but not passed on to the API.
