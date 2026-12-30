---
title: Connect an API
description: Tell Loom where an API is, how it takes its keys, and what it wants to see in every request.
weight: 10
keywords: [upstream, header, bearer, basic auth, private address, internal, localhost]
---
The examples continue the [quickstart](../start/quickstart.md) and use its variables `LOOM`, `ADMIN` and `APP`. In a new terminal, run its two blocks that begin with `. ./.env` again.

## Create a service

```bash
curl -sS $LOOM/admin/v1/services -H "$ADMIN" -d '{
  "name": "geo",
  "description": "Addresses and coordinates",
  "base_url": "https://api.geo.example/v2",
  "auth": {"type": "header", "name": "X-Api-Key"},
  "policy": {"timeout": "10s"}
}' | jq
```

```json {output=true}
{
  "id": "svc_gtfpsqyb2l2fsb4ca73kmejjcw",
  "tenant": "default",
  "name": "geo",
  "description": "Addresses and coordinates",
  "base_url": "https://api.geo.example/v2",
  "auth": {"type": "header", "name": "X-Api-Key"},
  "policy": {"timeout": "10s"},
  "status": "active",
  "revision": 1,
  "created_at": "2026-12-29T09:22:25.044062Z",
  "updated_at": "2026-12-29T09:22:25.044062Z"
}
```

- **`name`** is what callers write. It cannot be changed later, so prefer the name of the API over that of a project.
- **`base_url`** is the part that the addresses of all requests have in common. The path of an operation is added to it: here `/places` would become `https://api.geo.example/v2/places`.
- **`auth`** says how a request is signed.
- **`policy`** holds limits, timeouts and rules for repeating requests. What you leave out has a [sensible default](../reference/service.md#policy).

Only `name` and `base_url` are required.

## Say how the API takes its key

Look for "authentication" in the documentation of the API, and pick the line that fits:

| The API wants | `auth` |
| --- | --- |
| `Authorization: Bearer KEY` | `{"type": "bearer"}`, the default |
| `X-Api-Key: KEY` | `{"type": "header", "name": "X-Api-Key"}` |
| `Authorization: Token KEY` | `{"type": "header", "name": "Authorization", "prefix": "Token "}` |
| `?api_key=KEY` | `{"type": "query", "name": "api_key"}` |
| A user name and a password | `{"type": "basic"}`, and the secret of the key is `user:password` |
| Nothing | `{"type": "none"}` |

An API without keys still needs one entry in its pool, because quotas and pauses belong to a key. Give it a `label` and no `secret`.

APIs that want every request signed with a computed value, such as AWS or some payment providers, do not fit. So do those that hand out short-lived tokens over OAuth, unless something else keeps the key up to date by [rotating it](../operate/rotation.md#replace-a-key-of-an-api).

## Add headers that the API wants every time

Some APIs expect a version or the number of an account in each request. Such headers belong to the key, because accounts differ:

```bash
curl -sS $LOOM/admin/v1/services/geo/keys -H "$ADMIN" -d '{
  "label": "maps-team",
  "secret": "abcdefghijklmnopqrstuvwxyz",
  "headers": {"Geo-Version": "2026-01-01", "Geo-Account": "4711"}
}' | jq -c '{label, hint, header_names}'
```

```json {output=true}
{"label":"maps-team","hint":"…wxyz","header_names":["Geo-Account","Geo-Version"]}
```

Their values are encrypted together with the secret, and only their names are shown again.

## See whether it works

You can try a service before you describe a single operation. An administrator may send a request with an operation written into it:

```bash
curl -sS $LOOM/v1/route -H "$ADMIN" -d '{
  "service": "acme",
  "schema": {"method": "GET", "path": "/v1/items/{id}"},
  "params": {"path": {"id": 1}}
}' | jq '{status, body, error}'
```

```json {output=true}
{
  "status": 200,
  "body": {
    "id": "1",
    "internal_note": "not for clients",
    "name": "Item 1",
    "tags": null
  },
  "error": null
}
```

- A `status` of 200 means that address and key are right.
- `credentials_rejected` means that the API answered `401`. Compare `auth` with its documentation, and check that the key is meant for this environment.
- `egress_blocked` or `upstream_unreachable` mean that Loom does not reach the host, see [below](#connect-an-api-inside-your-network).

## Change a service

`PUT` replaces the whole service. What you leave out goes back to its default. So read it, change what you want, and send it back without the fields that only Loom sets:

```bash
curl -sS $LOOM/admin/v1/services/acme -H "$ADMIN" \
  | jq '{description, base_url, auth, policy, status} | .policy.timeout = "20s"' \
  | curl -sS -X PUT $LOOM/admin/v1/services/acme -H "$ADMIN" -d @- \
  | jq -c '{name, policy, revision}'
```

```json {output=true}
{"name":"acme","policy":{"timeout":"20s"},"revision":2}
```

The change takes effect at once. If you run several processes of Loom, the others follow within five seconds. In the [console](console.md) you change single fields and need none of this.

## Connect an API inside your network

By default Loom only calls public addresses, and only over HTTPS. That way nobody who may create a service can use Loom to look around in your network. If an internal API is meant to be reached, say so when you start Loom:

```sh
LOOM_EGRESS_CIDRS=10.20.0.0/16   # these private addresses may be called
LOOM_EGRESS_ALLOW_HTTP=true      # http:// is allowed, for all services
```

In the other direction, `LOOM_EGRESS_HOSTS=api.acme.example,*.geo.example` limits Loom to these hosts. See [Security](../operate/security.md#where-loom-may-connect-to).

## Several addresses of one API

**A sandbox and the real thing** are two services, such as `acme` and `acme-sandbox`. Their keys, limits and callers have nothing in common.

**An address for each account or region** goes into the key. A key with a `base_url` of its own uses that instead of the one of the service, so one pool can span regions:

```json key
{
  "label": "eu",
  "secret": "abcdefghijklmnopqrstuvwxyz",
  "base_url": "https://eu.api.acme.example"
}
```

If one address stops working, only the keys that use it are left out.

## Take a service out of use

With `"status": "disabled"` a service stays as it is, but every call to it is answered with `service_disabled`. `DELETE` removes it for good, with its keys and operations:

```bash
curl -sS -X DELETE $LOOM/admin/v1/services/geo -H "$ADMIN" -w '%{http_code}\n'
```

```text {output=true}
204
```
