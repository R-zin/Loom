---
title: Settings
description: Every environment variable of Loom, with its default.
weight: 90
keywords: [environment variables, configuration, options]
---
Loom reads its settings from environment variables, once, when it starts. It has no configuration file. If settings are wrong, it names them all and does not start.

Only `LOOM_MASTER_KEYS` is required. [Install](../start/install.md) shows a set to begin with, and [Production](../operate/production.md) what to change for real use.

Services, keys and callers are no settings. They are in the database, and the [admin API](admin-api.md) or the [console](../guides/console.md) change them while Loom runs.

## Storage and secrets

| Variable | Default | Meaning |
| --- | --- | --- |
| `LOOM_MASTER_KEYS` | required | The [master keys](../operate/security.md) that encrypt everything secret, as `name:key`, separated by commas. The first one encrypts, all of them decrypt. `loom keygen` makes one |
| `LOOM_ADMIN_TOKEN` | none | The token of the [first administrator](roles.md#the-first-administrator), with at least 24 characters. Without it, only callers from the database can sign in |
| `LOOM_DATABASE_URL` | `sqlite:loom.db` | `sqlite:` and a file, or `postgres://user:password@host/database`. `memory` forgets everything when Loom stops |

## Addresses

| Variable | Default | Meaning |
| --- | --- | --- |
| `LOOM_ADDR` | `:8080` | Where Loom listens for requests, the console and the admin API |
| `LOOM_OPS_ADDR` | `127.0.0.1:9090` | Where it offers its [metrics](metrics.md). They need no token, so keep this address private |
| `LOOM_CONSOLE` | `true` | `false` turns the console off |

## Where Loom may connect to

| Variable | Default | Meaning |
| --- | --- | --- |
| `LOOM_EGRESS_HOSTS` | any public host | The only hosts that services may have, separated by commas. `*.example.com` stands for all names below `example.com` |
| `LOOM_EGRESS_CIDRS` | none | Networks that are not public, but allowed all the same, such as `10.20.0.0/16` |
| `LOOM_EGRESS_ALLOW_HTTP` | `false` | `true` allows addresses that begin with `http://` |

[Security](../operate/security.md#where-loom-may-connect-to) explains what they protect from.

## Requests and stopping

| Variable | Default | Meaning |
| --- | --- | --- |
| `LOOM_MAX_BODY_BYTES` | `33554432` | The largest body that Loom reads at all. A service may set a lower limit with `max_request_bytes` |
| `LOOM_SHUTDOWN_DRAIN` | `3s` | How long Loom goes on as before when it is told to stop, while `/readyz` already says 503 |
| `LOOM_SHUTDOWN_TIMEOUT` | `25s` | How long it then waits for requests that are under way |

## Log and traces

| Variable | Default | Meaning |
| --- | --- | --- |
| `LOOM_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `LOOM_LOG_FORMAT` | `json` | `json` or `text` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | none | Where [traces](metrics.md#traces) go, for example `http://collector:4318`. Without it, there are none. The other variables of OpenTelemetry for OTLP over HTTP and for sampling work, too |

## Secrets from files

Every variable that begins with `LOOM_` can also name a file that holds the value. Add `_FILE` to its name:

```ini
LOOM_MASTER_KEYS_FILE=/run/secrets/loom_master_keys
LOOM_ADMIN_TOKEN_FILE=/run/secrets/loom_admin_token
```

This suits the secrets of Docker and Kubernetes. Spaces and line breaks around the value do not matter. If both variables are set, the file counts. A variable that is empty counts as not set.
