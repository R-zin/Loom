---
title: Commands
description: The program loom, and the fake API that comes with it.
weight: 120
keywords: [cli, command line, mock]
---
There are two programs: `loom`, and `mockupstream`, an API for trying things out. `make build` puts both into the folder `bin/`.

## `loom`

| Command | What it does |
| --- | --- |
| `loom` | Runs the server until it is told to stop. All its [settings](settings.md) are environment variables |
| `loom keygen` | Prints a new master key with a name, such as `k20261229:…` |
| `loom healthcheck` | Asks the Loom on this machine, at the port of `LOOM_ADDR`, whether it is ready |

| Exit code | Meaning |
| --- | --- |
| 0 | It has stopped as it was told to, or it is ready |
| 1 | An error. The reason is on standard error, in a line that begins with `loom:` |
| 2 | There is no such command |

The server ends with `SIGTERM` or `SIGINT`, which is Ctrl+C. It then [finishes what is under way](../operate/production.md#what-happens-when-loom-stops). A second signal ends it at once.

The log goes to standard output.

## `mockupstream`

This is the API behind the examples in this documentation. It accepts three keys, allows each of them five requests in ten seconds, and answers a sixth one with 429. So you can watch Loom work without an account anywhere.

| Option | Default | Meaning |
| --- | --- | --- |
| `-addr` | `:9000` | Where it listens |
| `-keys` | `demo-key-1,demo-key-2,demo-key-3` | The keys that it accepts, as `X-Api-Key` or as a bearer token |
| `-limit` | `5` | Requests per key and window. `0` means no limit |
| `-window` | `10s` | How long a window is |
| `-latency` | `20ms` | How long every answer takes |

| Request | Answer |
| --- | --- |
| `GET /v1/items/{id}` | an item with `id`, `name`, `tags` and `internal_note` |
| `POST /v1/messages` | the text of `prompt`, after "You said:". With `"stream": true`, the same as a stream of events, word by word |
| `GET /v1/status/{code}` | the status that you ask for, from 200 to 599 |
| `GET /stats` | for each key: `ok` counts the good answers, `limited` the 429, and `violations` the requests that came although the API had told this key to wait |

Run it without a limit, for example, and ask it for something:

```sh
bin/mockupstream -limit 0
```

```bash
curl -sS http://localhost:9000/v1/items/7 -H "X-Api-Key: demo-key-1"
```

```json {output=true}
{"id": "7", "name": "Item 7", "tags": null, "internal_note": "not for clients"}
```

A Loom on the same machine only calls it if you allow that. See [how to try Loom without a real API](../start/install.md#try-it-without-a-real-api).
