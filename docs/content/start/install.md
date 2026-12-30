---
title: Install Loom
description: Build Loom from source or as a container image, and start it with a database file and no other service.
weight: 30
keywords: [download, setup, binary, docker, container, local]
---
Loom is a single program without dependencies. It keeps its data in a SQLite file or in PostgreSQL. The [quickstart](quickstart.md) starts everything at once with Docker Compose. This page is for running Loom by itself.

## Build it

With Go 1.26 or newer:

```sh
git clone https://github.com/R-zin/Loom.git && cd Loom
make build
```

This writes two programs to `bin/`: `loom`, and `mockupstream`, the fake API for trials.

Or as a container image, which needs Docker and no Go:

```sh
git clone https://github.com/R-zin/Loom.git && cd Loom
docker build -t loom .
```

There are no finished releases or images to download yet.

## Create its two secrets

Loom needs a master key, which encrypts the keys of your APIs, and a token for the first administrator. Write both to a file that only you can read:

```sh
umask 077
cat > .env <<EOF
LOOM_MASTER_KEYS=$(bin/loom keygen)
LOOM_ADMIN_TOKEN=$(openssl rand -hex 24)
EOF
```

If you have built the image instead, use `docker run --rm loom keygen` in place of `bin/loom keygen`.

> [!WARNING]
> Keep a copy of the master key in a safe place, away from the database. Without it nobody can decrypt the stored keys, and that includes you.

## Start it

```sh
set -a; . ./.env; set +a
bin/loom
```

Loom now listens on port 8080 and has created the file `loom.db` in the current directory. Or with the image, which keeps its data in the volume `loom-data`:

```sh
docker run -d --name loom --env-file .env \
  -p 127.0.0.1:8080:8080 -v loom-data:/data loom
```

Ask whether it is ready:

```sh
curl http://127.0.0.1:8080/readyz
```

The console is at <http://127.0.0.1:8080/console/>. Sign in with the value of `LOOM_ADMIN_TOKEN`.

## Try it without a real API

Loom refuses to call private addresses or to use plain HTTP, because both are rarely meant. The fake API on your own machine needs both, so allow them there:

```sh
bin/mockupstream -addr 127.0.0.1:9000 &
LOOM_EGRESS_CIDRS=127.0.0.0/8 LOOM_EGRESS_ALLOW_HTTP=true bin/loom
```

Then follow the [quickstart](quickstart.md#put-the-api-behind-loom) from the first service on, with `http://127.0.0.1:9000` as `base_url`.

## Choose a database

| `LOOM_DATABASE_URL` | Good for |
| --- | --- |
| `sqlite:loom.db`, the default | One process. Nothing else has to run, and all data is in one file |
| `postgres://user:password@host/loom` | Several processes, or if you run PostgreSQL anyway |
| `memory` | Tests. Everything is gone when Loom stops |

Loom creates its tables itself, and changes them when you start a newer version.

## Where to go next

- [Settings](../reference/settings.md) lists every environment variable.
- [Run Loom in production](../operate/production.md) covers TLS, health checks and several processes.
