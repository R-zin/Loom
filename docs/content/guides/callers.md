---
title: Callers and permissions
description: Give every application, person and agent a token of its own that permits what it needs and no more.
weight: 60
keywords: [token, authentication, authorization, access, tenant, users]
---
The examples continue the [quickstart](../start/quickstart.md) and use its variables.

## Create a caller

```bash
curl -sS $LOOM/admin/v1/callers -H "$ADMIN" -d '{
  "name": "report-job",
  "role": "client",
  "services": ["acme"],
  "rate_limit": {"requests": 600, "per": "1h"},
  "expires_at": "2027-12-31T00:00:00Z"
}' | jq
```

```json {output=true}
{
  "id": "clr_n5xq7tkv2mzhw4rjc6ydpb3gsa",
  "tenant": "default",
  "name": "report-job",
  "role": "client",
  "services": ["acme"],
  "rate_limit": {"requests": 600, "per": "1h0m0s"},
  "status": "active",
  "expires_at": "2027-12-31T00:00:00Z",
  "revision": 1,
  "created_at": "2026-12-29T10:02:11.301204Z",
  "updated_at": "2026-12-29T10:02:11.301204Z",
  "token": "loom_…"
}
```

The token is shown this once. Loom keeps only a hash of it, so put it where the application reads its secrets. If it gets lost, [make a new one](../operate/rotation.md#replace-the-token-of-a-caller).

- **`role`** says what kind of things the caller may do.
- **`services`** limits it to these. Without the list, it may use all services of its tenant.
- **`rate_limit`** keeps one caller from using up the pool for all others. It counts every request to Loom, whichever service it is for.
- **`expires_at`** is a good idea for everything temporary: a trial, a contractor, an agent.

Give each application a caller of its own. Then you can see in the logs who does what, and take back one token without stopping the others.

## Choose the role

| Role | Fits | May |
| --- | --- | --- |
| `client` | Applications, and agents that use tools | call operations |
| `agent` | Agents and scripts that write their own requests | also send requests with an operation written into them |
| `viewer` | Dashboards | look at services, keys and operations. Secrets are never shown |
| `operator` | Scripts and people who look after APIs and keys | manage services, keys and operations |
| `admin` | Whoever is responsible for a team's use of Loom | do all of the above, manage callers, and use pass-through |
| `platform_admin` | Whoever runs Loom | do everything, in every tenant |

Single permissions can be added with `scopes`. An application that uses the SDK of a provider needs one in addition to its role:

```json caller
{
  "name": "chat-app",
  "role": "client",
  "services": ["acme"],
  "scopes": ["route:passthrough"]
}
```

[Callers, roles and scopes](../reference/roles.md) lists every scope and what it permits.

Nobody can create or change a caller that may do more than they may do themselves, or whose token lives longer. So an `admin` who may use only `acme` can only create callers for `acme`.

## Find out what a token permits

Every token may ask about itself:

```bash
curl -sS $LOOM/admin/v1/me -H "$APP" | jq -c '{name, role, scopes, services}'
```

```json {output=true}
{"name":"web-app","role":"client","scopes":["route:operation"],"services":["acme"]}
```

## Replace the first token

`LOOM_ADMIN_TOKEN` from the environment may do everything, never expires and has no name in the logs other than `bootstrap`. It is meant for the beginning. Create an administrator for yourself, and then remove the variable:

```bash
curl -sS $LOOM/admin/v1/callers -H "$ADMIN" \
  -d '{"name": "alex", "role": "platform_admin"}' \
  | jq -r '"ALEX_TOKEN=" + .token' >> .env
```

If all administrators lose their tokens, set the variable again and restart Loom.

## Change, disable or delete a caller

`PUT` replaces a caller except for its name and token, and `DELETE` removes it. With `"status": "disabled"` the token stops working, but the caller stays:

```bash
id=$(curl -sS $LOOM/admin/v1/callers -H "$ADMIN" \
  | jq -r '.callers[] | select(.name == "report-job").id')
curl -sS -X PUT $LOOM/admin/v1/callers/$id -H "$ADMIN" \
  -d '{"role": "client", "services": ["acme"], "status": "disabled"}' \
  | jq -c '{name, status, expires_at}'
```

```json {output=true}
{"name":"report-job","status":"disabled","expires_at":null}
```

As you see, `expires_at` is gone, because the new version did not mention it. If you run several processes of Loom, it takes up to five seconds until all of them know about a change.

## Keep teams apart

One Loom can serve several teams or customers that must not see each other. Each is a **tenant** with its own services, keys, operations and callers. Names only need to be unique within a tenant, so two of them can have a service `acme` with different keys.

A platform administrator chooses the tenant with the header `X-Loom-Tenant`. A tenant begins to exist when you use it for the first time. Create its first administrator, and hand over the token:

```bash
curl -sS $LOOM/admin/v1/callers -H "$ADMIN" -H "X-Loom-Tenant: team-blue" \
  -d '{"name": "blue-admin", "role": "admin"}' \
  | jq -r '"BLUE_ADMIN_TOKEN=" + .token' >> .env
. ./.env
curl -sS $LOOM/admin/v1/me -H "Authorization: Bearer $BLUE_ADMIN_TOKEN" \
  | jq -c '{name, tenant}'
```

```json {output=true}
{"name":"blue-admin","tenant":"team-blue"}
```

All other callers belong to exactly one tenant and cannot leave it. For them, whatever belongs to another tenant does not exist. If you do not need tenants, ignore them: everything is then in the tenant `default`.
