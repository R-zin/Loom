---
title: Admin API
description: The endpoints that manage services, keys, operations and callers.
weight: 20
keywords: [rest, create, change, delete, list]
---
Everything that the [console](../guides/console.md) can do, this API can do too. Send the token of a caller as `Authorization: Bearer TOKEN` and JSON as the body. The right column says which [scope](roles.md#scopes) the caller needs. In addition, a caller only reaches the services in its list.

## Services

| Endpoint | What it does | Scope |
| --- | --- | --- |
| `GET /admin/v1/services` | Lists the services | `vault:read` |
| `POST /admin/v1/services` | Creates a [service](service.md#service) | `vault:write` |
| `GET /admin/v1/services/{service}` | Returns one | `vault:read` |
| `PUT /admin/v1/services/{service}` | Replaces everything but its name | `vault:write` |
| `DELETE /admin/v1/services/{service}` | Deletes it, with its keys and operations | `vault:write` |
| `GET /admin/v1/services/{service}/status` | Tells the [state of each key](key-states.md) at this moment | `vault:read` |

## Keys

| Endpoint | What it does | Scope |
| --- | --- | --- |
| `GET /admin/v1/services/{service}/keys` | Lists the keys without their secrets, in the order in which they were created | `vault:read` |
| `POST /admin/v1/services/{service}/keys` | Adds a [key](service.md#key) | `vault:write` |
| `GET /admin/v1/services/{service}/keys/{key}` | Returns one | `vault:read` |
| `PATCH /admin/v1/services/{service}/keys/{key}` | Changes the fields that you send. `null` leaves a field as it is | `vault:write` |
| `DELETE /admin/v1/services/{service}/keys/{key}` | Deletes it | `vault:write` |
| `POST /admin/v1/services/{service}/keys/{key}/rotate` | Replaces the `secret`, and the `headers` if you send them | `vault:write` |
| `POST /admin/v1/services/{service}/keys/{key}/disable` | Takes it out of the pool. No body | `vault:write` |
| `POST /admin/v1/services/{service}/keys/{key}/enable` | Puts it back. No body | `vault:write` |

`{key}` is the `id` of the key, such as `key_odq5aaovstu6v2tz2nc2k5sxqd`.

## Operations

| Endpoint | What it does | Scope |
| --- | --- | --- |
| `GET /admin/v1/services/{service}/operations` | Lists the operations | `vault:read` |
| `GET /admin/v1/services/{service}/operations/{operation}` | Returns one | `vault:read` |
| `PUT /admin/v1/services/{service}/operations/{operation}` | Creates an [operation](operation.md) or replaces it | `vault:write` |
| `DELETE /admin/v1/services/{service}/operations/{operation}` | Deletes it | `vault:write` |

An operation comes back as `{"name": "get-item", "spec": {…}, "updated_at": "…"}`. What you send with `PUT` is only what stands in `spec`.

## Callers

| Endpoint | What it does | Scope |
| --- | --- | --- |
| `GET /admin/v1/callers` | Lists the callers | `callers:manage` |
| `POST /admin/v1/callers` | Creates a [caller](roles.md#caller). The answer has its `token`, this once | `callers:manage` |
| `GET /admin/v1/callers/{caller}` | Returns one | `callers:manage` |
| `PUT /admin/v1/callers/{caller}` | Replaces everything but its name and its token | `callers:manage` |
| `DELETE /admin/v1/callers/{caller}` | Deletes it. Its token ends at once | `callers:manage` |
| `POST /admin/v1/callers/{caller}/rotate` | Makes a new `token`, and the old one ends at once. No body | `callers:manage` |

`{caller}` is the `id` of the caller, such as `clr_fgwt2hq6mzkx4ybvn3adjr5eos`.

## Other endpoints

| Endpoint | What it does | Scope |
| --- | --- | --- |
| `GET /admin/v1/me` | Tells whose token this is, and what it permits | any token |
| `POST /admin/v1/vault/rewrap` | Encrypts all data keys with the first master key, [see how to replace it](../operate/rotation.md#replace-the-master-key) | `platform:admin` |

```bash
curl -sS $LOOM/admin/v1/me -H "$APP" | jq
```

```json {output=true}
{
  "expires_at": null,
  "id": "clr_fgwt2hq6mzkx4ybvn3adjr5eos",
  "name": "web-app",
  "role": "client",
  "scopes": ["route:operation"],
  "services": ["acme"],
  "tenant": "default"
}
```

## Rules for all of them

- **Status.** `POST` that creates something answers 201, `DELETE` 204 without a body, everything else 200.
- **Lists** are wrapped: `{"services": […]}`, `{"keys": […]}`, `{"operations": […]}`, `{"callers": […]}`. They are complete. There are no pages to turn.
- **`PUT` replaces everything.** What you leave out goes back to its default.
- **Read-only fields** such as `id` and `created_at` are refused in a request. Take them out before you send back what you have read.
- **Unknown fields** are refused with `invalid_json`. So a typing error does not go unnoticed.
- **Two changes at once.** If somebody else changes the same thing at the same moment, one of you gets `conflict`. Read it again, then change it.
- **Several processes.** A change holds at once in the process that made it, and in all others within five seconds.
- **Bodies** may be up to 1 MiB large.
- **Tenants.** You see the tenant of your token. With the scope `platform:admin`, the header `X-Loom-Tenant: NAME` selects another one.
