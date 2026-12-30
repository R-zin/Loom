---
title: Run Loom in production
linkTitle: Production
description: What to settle before real traffic arrives, with examples for a reverse proxy, Docker, Kubernetes and systemd.
weight: 10
keywords: [deploy, deployment, docker, compose, replicas, scaling, high availability, load balancer]
---
Loom is one program. It needs a database, and something in front of it that speaks TLS.

## Before real traffic arrives

1. **Keep a copy of the master key** in a safe place, away from the database. [Backup and upgrades](backup.md) says more.
2. **Put TLS in front.** Loom itself speaks plain HTTP.
3. **List the APIs that Loom may call** in `LOOM_EGRESS_HOSTS`. Then nobody can make it send a key [elsewhere](security.md#where-loom-may-connect-to).
4. **Create an administrator for each person,** and [remove `LOOM_ADMIN_TOKEN`](../guides/callers.md#replace-the-first-token).
5. **Keep the port with the metrics private.** It asks for no token. Collect them, and [set alerts](monitoring.md).
6. **Give Loom 40 seconds to stop,** so that no request gets lost.
{.steps}

## One process or several

One process on four cores answers about 20,000 requests a second. That is more than most pools of keys may send. You need several processes for another reason: so that the others go on when a machine fails, or when you start a new version.

| | One process | Several processes |
| --- | --- | --- |
| Database | SQLite, one file on a local disk | PostgreSQL |
| While it restarts | Calls fail for a few seconds | The others answer |
| Quotas of keys | As the provider sets them | Divided by the number of processes |

Loom starts with about 30 MB of memory. It keeps up to 200 MB of compiled operations and stored answers, and every request and answer that is under way. Half a gigabyte is a good start, and more if many large answers arrive at the same time.

## Run more than one

Start every process with the same `LOOM_MASTER_KEYS` and the same PostgreSQL database, and put a load balancer in front. Any process can answer any call. A change that you make through one of them reaches the others within five seconds.

What a process learns or counts while it runs stays with it. Asking the others before every request would cost more time than it is worth. So keep in mind:

| Each process has its own | What to do about it |
| --- | --- |
| Count for the quota of a key, for `rate_limit` and for `max_in_flight` | Divide them. With two processes, give each key half of what the provider allows |
| Knowledge of which keys rest and which APIs are down | Nothing. Each finds out by itself |
| Answers stored for idempotency keys | If you rely on them, let the load balancer send a caller always to the same process |

If the number of processes changes all the time, leave the quotas out. Loom then learns the limits from the answers of the API.

## Put TLS in front

[Caddy](https://caddyserver.com) gets and renews the certificate by itself:

```text {file="Caddyfile"}
loom.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

The same with nginx:

```nginx {file="loom.conf"}
server {
    listen 443 ssl;
    server_name loom.example.com;
    ssl_certificate     /etc/ssl/loom.pem;
    ssl_certificate_key /etc/ssl/loom.key;

    client_max_body_size 32m;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_buffering off;
        proxy_read_timeout 10m;
    }
}
```

Whatever you use, check three of its settings:

- **It must not collect answers** before it passes them on, or streams stop flowing. That is `proxy_buffering off`.
- **It must wait long enough:** longer than the longest `timeout` of your services.
- **It must let large requests through,** if you send any. Loom itself takes up to 32 MiB, or what `LOOM_MAX_BODY_BYTES` says.

## Health checks

| Address | Answers 200 as long as | Use it to |
| --- | --- | --- |
| `/healthz` | the process runs | restart it if there is no answer |
| `/readyz` | it reaches its database and is not about to stop | decide whether it gets requests |

Neither needs a token. The container image has no shell and no `curl`. Use `loom healthcheck` there, which asks `/readyz` and ends with 0 or 1.

If the database fails, `/readyz` fails too, although Loom can still answer. It knows the services that it has used, and for five minutes also their callers. So do not take a process out after the first failed check. Otherwise a short outage of the database stops everything.

## What happens when Loom stops

1. It receives `SIGTERM`. From now on `/readyz` answers 503, but calls are still answered. This lasts 3 seconds, so that load balancers can notice.
2. It accepts no new connections, and waits up to 25 seconds for calls that are under way.
3. It ends. What was still running is cut off, such as a very long stream.
{.steps}

`LOOM_SHUTDOWN_DRAIN` and `LOOM_SHUTDOWN_TIMEOUT` change both times. If your load balancer asks only every ten seconds, raise the first. Whatever starts and stops Loom must wait longer than both together: 40 seconds are right for the defaults. Docker waits for 10 seconds and Kubernetes for 30, unless you tell them.

## With Docker

```sh
docker run -d --name loom --restart unless-stopped \
  --env-file .env -v loom-data:/data \
  --read-only --cap-drop ALL --security-opt no-new-privileges \
  --stop-timeout 40 -p 127.0.0.1:8080:8080 loom
```

[`docker-compose.yml`](https://github.com/R-zin/Loom/blob/main/docker-compose.yml) in the repository shows the same with PostgreSQL and Prometheus. It is made for the demo. For real use, remove the fake API and the two settings with `EGRESS` in their name.

## With Kubernetes

Build the image and push it to your registry. Put `LOOM_MASTER_KEYS` and `LOOM_DATABASE_URL` into a file, and make a secret of it:

```sh
kubectl create secret generic loom --from-env-file=loom.env
```

Then adapt this:

```yaml {file="loom.yaml"}
apiVersion: apps/v1
kind: Deployment
metadata:
  name: loom
spec:
  replicas: 2
  selector:
    matchLabels: {app: loom}
  template:
    metadata:
      labels: {app: loom}
    spec:
      terminationGracePeriodSeconds: 40
      containers:
        - name: loom
          image: registry.example.com/loom:1
          envFrom:
            - secretRef: {name: loom}
          env:
            - {name: LOOM_OPS_ADDR, value: ":9090"}
            - {name: LOOM_EGRESS_HOSTS, value: "api.acme.example"}
          ports:
            - {name: http, containerPort: 8080}
            - {name: metrics, containerPort: 9090}
          livenessProbe:
            httpGet: {path: /healthz, port: http}
          readinessProbe:
            httpGet: {path: /readyz, port: http}
            periodSeconds: 5
            failureThreshold: 12  # go on for a minute without the database
          resources:
            requests: {cpu: 250m, memory: 256Mi}
            limits: {memory: 1Gi}
          securityContext:
            runAsNonRoot: true
            runAsUser: 65532
            readOnlyRootFilesystem: true
            allowPrivilegeEscalation: false
            capabilities: {drop: [ALL]}
---
apiVersion: v1
kind: Service
metadata:
  name: loom
spec:
  selector: {app: loom}
  ports:
    - {name: http, port: 80, targetPort: http}
```

Create one Loom from this before you raise `replicas`, and divide the quotas by their number.

## On a Linux machine

Copy `bin/loom` to `/usr/local/bin`, and write the secrets to `/etc/loom/env`, readable only for root. Then let systemd run it:

```ini {file="/etc/systemd/system/loom.service"}
[Unit]
Description=Loom
Wants=network-online.target
After=network-online.target

[Service]
ExecStart=/usr/local/bin/loom
EnvironmentFile=/etc/loom/env
Environment=LOOM_ADDR=127.0.0.1:8080
Environment=LOOM_DATABASE_URL=sqlite:/var/lib/loom/loom.db
DynamicUser=yes
StateDirectory=loom
ProtectHome=yes
Restart=on-failure
TimeoutStopSec=40

[Install]
WantedBy=multi-user.target
```

```sh
systemctl enable --now loom
```

`DynamicUser` gives Loom a user of its own, who may write to `/var/lib/loom` and nowhere else. The database is there, and no other user can read it.
