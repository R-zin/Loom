# Running Loom

There are no ready-made images or binaries: build Loom from its source, <https://github.com/R-zin/Loom>.

- [Try it with Docker](#try-it-with-docker)
- [Without Docker](#without-docker)
- [Settings](#settings)
- [Production](#production)
- [Changing the master key](#changing-the-master-key)

## Try it with Docker

This needs `git`, Docker, `make` and `openssl`:

```sh
git clone https://github.com/R-zin/Loom && cd Loom
make up
```

Loom then runs at `http://127.0.0.1:8080`, its console at `/console/` and Prometheus at `http://127.0.0.1:9091`. The first
`make up` writes random secrets to `.env` in the checkout. To give another project the address and the token, without
showing it:

```sh
{ printf '\nLOOM_URL=http://127.0.0.1:8080\n'; grep '^LOOM_ADMIN_TOKEN=' ../Loom/.env; } >> .env
```

The stack includes a fake API for trials: `http://mockupstream:9000`, with `GET /v1/items/{id}` and `POST /v1/messages`.
It takes the keys `demo-key-1`, `demo-key-2` and `demo-key-3` as bearer tokens, 5 requests per 10 seconds each.

`make down` stops the stack and keeps its data. `docker compose down -v` deletes every stored key, and deleting `.env`
makes them unreadable, because it holds `LOOM_MASTER_KEYS`. Do neither unless the user says so.

## Without Docker

This needs Go 1.26 or newer. In a checkout of Loom:

```sh
make build
umask 077
[ -f .env ] || printf 'LOOM_MASTER_KEYS=%s\nLOOM_ADMIN_TOKEN=%s\n' "$(bin/loom keygen)" "$(openssl rand -hex 24)" > .env
```

Then start it in the background. The data is in `loom.db` in the current directory:

```sh
set -a; . ./.env; set +a
LOOM_ADDR=127.0.0.1:8080 bin/loom
```

`curl -sS http://127.0.0.1:8080/readyz` tells when it is ready.

An API on the same machine or in a private network needs `LOOM_EGRESS_CIDRS` (such as `127.0.0.0/8`), and
`LOOM_EGRESS_ALLOW_HTTP=true` if it has no TLS. Do this for development, not in production.

## Settings

Loom reads its settings from environment variables. Each can also come from a file, named by the same variable with
`_FILE` at the end, which suits container secrets.

| Variable | Default | |
| --- | --- | --- |
| `LOOM_MASTER_KEYS` | required | encrypts the stored keys; `loom keygen` creates one |
| `LOOM_ADMIN_TOKEN` | none | the first administrator, at least 24 characters |
| `LOOM_DATABASE_URL` | `sqlite:loom.db` | or `postgres://…`, or `memory`, which keeps nothing |
| `LOOM_ADDR` | `:8080` | where the API listens |
| `LOOM_OPS_ADDR` | `127.0.0.1:9090` | `/metrics` for Prometheus, without authentication |
| `LOOM_CONSOLE` | `true` | serves the web console |
| `LOOM_EGRESS_HOSTS` | any public host | the hosts that services may use, such as `api.acme.example,*.example.com` |
| `LOOM_EGRESS_CIDRS` | none | private address ranges to permit |
| `LOOM_EGRESS_ALLOW_HTTP` | `false` | permits upstreams without TLS |
| `LOOM_MAX_BODY_BYTES` | `33554432` | the largest request body |
| `LOOM_SHUTDOWN_DRAIN` | `3s` | how long it serves on after `/readyz` has turned to 503 |
| `LOOM_SHUTDOWN_TIMEOUT` | `25s` | how long it then waits for requests under way |
| `LOOM_LOG_LEVEL`, `LOOM_LOG_FORMAT` | `info`, `json` | or `debug`, `warn`, `error`; `text` |

## Production

- Back up `LOOM_MASTER_KEYS` apart from the database. Without it, the stored keys are lost.
- Loom speaks plain HTTP. Put a load balancer or reverse proxy with TLS in front, and switch off its response buffering for
  streams. Probe `/readyz`, and `/healthz` for liveness.
- List the APIs in `LOOM_EGRESS_HOSTS`. Leave `LOOM_EGRESS_CIDRS` and `LOOM_EGRESS_ALLOW_HTTP` unset.
- Create a caller with the role `platform_admin`, then unset `LOOM_ADMIN_TOKEN`.
- Use PostgreSQL if there is more than one replica. Limits, cooldowns and stored answers are not shared between
  replicas: with *n* of them, give each key 1/*n* of its quota.
- Give the process 40 seconds to stop, more than `LOOM_SHUTDOWN_DRAIN` and `LOOM_SHUTDOWN_TIMEOUT` together.
- Keep `LOOM_OPS_ADDR` off public networks.

## Changing the master key

1. Put a new key in front: `LOOM_MASTER_KEYS=NEW,OLD`, with `NEW` from `loom keygen`. If both carry the same date before
   the colon, rename the new one. Restart every replica.
2. `POST /admin/v1/vault/rewrap` with the scope `platform:admin`, until it answers `"failed": 0`.
3. Remove the old key and restart.
