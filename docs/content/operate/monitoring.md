---
title: Monitoring
description: What to watch, when to be woken up, and how to follow a single request through the log.
weight: 50
keywords: [prometheus, grafana, observability, tracing, audit]
---
Loom tells what it does through metrics, a log and traces. How each key is doing at this moment, you see in the [console](../guides/console.md) or with the [status of a service](../reference/key-states.md).

## Metrics

Loom offers its metrics in the format of Prometheus, on an address of its own. `LOOM_OPS_ADDR` sets it, and the default is `127.0.0.1:9090`. They need no token, so let only Prometheus reach this address.

```yaml {file="prometheus.yml"}
scrape_configs:
  - job_name: loom
    static_configs:
      - targets: ["loom:9090"]
```

If you run several processes, list them all. Each one counts only for itself.

| You want to know | Query |
| --- | --- |
| how many requests come in | `sum by (service) (rate(loom_requests_total[5m]))` |
| how many of them Loom refuses, and why | `sum by (service, code) (rate(loom_requests_total{code!="200"}[5m]))` |
| how long nearly all of them take at most | `histogram_quantile(0.95, sum by (service, le) (rate(loom_request_duration_seconds_bucket[5m])))` |
| how often the API fails or refuses a key | `sum by (service, outcome) (rate(loom_upstream_attempts_total{outcome!="success"}[5m]))` |
| which keys reach the provider's limit | `sum by (service, key_id) (increase(loom_upstream_rate_limited_total[1h]))` |
| how many keys are ready | `loom_keys{state="ready"}` |

`code="200"` says that the API has answered, not that the answer was a good one. For streams and pass-through, `code` is the status of the API itself. The label `service` starts with the tenant, as in `default/acme`. The [reference](../reference/metrics.md) lists all metrics.

## Alerts

These five cover what a person has to act on:

```yaml {file="loom.rules.yml"}
groups:
  - name: loom
    rules:
      - alert: LoomIsDown
        expr: up{job="loom"} == 0
        for: 1m
      - alert: LoomHasNoKeyReady
        expr: loom_keys{state="ready"} == 0
        for: 2m
      - alert: LoomKeyRefused
        expr: loom_keys{state="auth_rejected"} > 0
      - alert: LoomApiFails
        expr: |
          sum by (service) (
            rate(loom_upstream_attempts_total{outcome="failure"}[5m])
          ) / sum by (service) (
            rate(loom_upstream_attempts_total[5m])
          ) > 0.2
        for: 5m
      - alert: LoomLimitReached
        expr: sum by (service) (rate(loom_requests_total{code="429"}[5m])) > 0
        for: 10m
```

| Alert | What has happened | What you do |
| --- | --- | --- |
| `LoomIsDown` | Prometheus does not reach a process | Look at the last lines of its log |
| `LoomHasNoKeyReady` | All keys of a service rest, or the API has refused them. Requests fail | Look at the [states of the keys](../reference/key-states.md) |
| `LoomKeyRefused` | The API does not accept a key anymore | [Replace the key](rotation.md#replace-a-key-of-an-api) |
| `LoomApiFails` | More than a fifth of all attempts at an API fail | Look at the provider's status page |
| `LoomLimitReached` | For ten minutes, Loom has had to refuse requests, because no key had quota left | Add keys, ask the provider for a higher limit, or send less |

## Logs

Loom writes one line of JSON for each event to its standard output. The field `msg` says what happened:

| `msg` | What has happened |
| --- | --- |
| `request` | Loom has answered a request. The line has the path, the status and the duration |
| `upstream attempt failed` | The API failed or refused a key. The line says which key, and why |
| `taken out of rotation` | A key or an address rests. The line says for how long, and why |
| `tool call` | An AI agent has used a tool |
| `admin change` | Somebody has changed something, [see below](#who-changed-what) |
| `request failed` | Something went wrong inside Loom, and the caller got `internal` |
| `using stale configuration` | The database does not answer. Loom goes on with what it knew last |

Every line about a request has its `request_id`. The caller has the same ID, from the answer and from the header `X-Request-ID`. So one ID is enough to see what became of a request. This one met an API that was down:

```sh
docker compose logs --no-log-prefix loom \
  | jq -r 'select(.request_id == "req_goa66obipbtw6fivmqdyan66dp")
      | "\(.status) \(.msg) \(.key_id // "")"'
```

```text {output=true}
503 upstream attempt failed key_odq5aaovstu6v2tz2nc2k5sxqd
503 upstream attempt failed key_vi6u3txxknzgrah2tnjgczsd3u
503 upstream attempt failed key_a2e3wy7y6iljk25iydu6in4wkd
200 request
```

If your program has an ID of its own for each request, send it as `X-Request-ID`, and Loom uses that one.

With `LOOM_LOG_LEVEL=debug`, the log also has the requests that watch Loom itself, such as those to `/readyz`. `LOOM_LOG_FORMAT=text` is easier to read by eye. Query strings, headers and bodies are never logged.

## Who changed what

Every change leaves a line, whether it was made with the admin API or in the console:

```sh
docker compose logs --no-log-prefix loom \
  | jq 'select(.audit) | {time, caller_id, action, service, key_id}'
```

```json {output=true}
{
  "time": "2026-12-29T09:51:07.113412Z",
  "caller_id": "clr_fgwt2hq6mzkx4ybvn3adjr5eos",
  "action": "POST /admin/v1/services/{service}/keys/{key}/rotate",
  "service": "acme",
  "key_id": "key_odq5aaovstu6v2tz2nc2k5sxqd"
}
```

`caller_id` says who it was, and `GET /admin/v1/callers/{caller}` tells the name to it. `bootstrap` is whoever used `LOOM_ADMIN_TOKEN`. That is one more reason to give each person [a token of their own](../guides/callers.md#replace-the-first-token).

Loom does not keep its log. Send it to where it is safe from those who are on it.

## Traces

If you collect traces with OpenTelemetry, tell Loom where:

```ini
OTEL_EXPORTER_OTLP_ENDPOINT=http://collector:4318
```

Loom sends them with OTLP over HTTP. A trace shows the request, and in it every attempt at the API, with the ID of the key and the outcome. If your program sends the header `traceparent`, Loom continues that trace. It does not tell the API about it.

To keep only a part of the traces, for example one in ten:

```ini
OTEL_TRACES_SAMPLER=parentbased_traceidratio
OTEL_TRACES_SAMPLER_ARG=0.1
```

Each line of the log has a `trace_id`, with or without a collector.
