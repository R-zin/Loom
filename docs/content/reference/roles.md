---
title: Callers, roles and scopes
description: Every field of a caller, and what each role and scope permits.
weight: 60
keywords: [permissions, rbac, access]
---
[Callers](../guides/callers.md) explains whom to give a token, and how. This page lists every field, role and scope.

## Caller

```json caller
{
  "name": "web-app",
  "role": "client",
  "services": ["acme"],
  "rate_limit": {"requests": 100, "per": "1s", "burst": 50},
  "expires_at": "2099-01-01T00:00:00Z"
}
```

| Field | Default | Meaning |
| --- | --- | --- |
| `name` | required | Once per tenant. Up to 63 lowercase letters, digits, `.`, `_` and `-`. It cannot be changed |
| `role` | none | A [role](#roles). Without one, there have to be `scopes` |
| `scopes` | none | Single [scopes](#scopes) in addition to the role |
| `services` | all of its tenant | The only services that it may use or manage. Up to 1000 names |
| `rate_limit` | none | A [rate limit](service.md#rate-limit) for all its requests to Loom together, whatever they are |
| `status` | `active` | `disabled` refuses its token |
| `expires_at` | never | From then on, its token is refused |

Answers also have `id`, `tenant`, `revision`, `created_at` and `updated_at`. `token` is only in the answer to the creation and to `rotate`. Loom stores no more than a hash of it.

## Roles

| Role | Scopes | For |
| --- | --- | --- |
| `client` | `route:operation` | applications, and AI agents that use tools |
| `agent` | `route:operation`, `route:inline` | programs that write operations themselves |
| `viewer` | `vault:read` | people and programs that only watch |
| `operator` | `vault:read`, `vault:write` | those who connect APIs and manage keys, but do not call them |
| `admin` | `vault:read`, `vault:write`, `callers:manage`, `route:operation`, `route:inline`, `route:passthrough` | whoever is responsible for a tenant |
| `platform_admin` | `platform:admin` | whoever runs Loom |

## Scopes

| Scope | Permits |
| --- | --- |
| `route:operation` | calling the operations of a service, with `/v1/route` and as tools with `/mcp` |
| `route:inline` | sending an operation along with a request, instead of the name of one |
| `route:passthrough` | sending any request through `/v1/proxy` |
| `vault:read` | seeing services, operations, keys without their secrets, and the state of the keys |
| `vault:write` | creating, changing and deleting services, operations and keys |
| `callers:manage` | managing callers |
| `platform:admin` | everything, in every tenant |

> [!WARNING]
> Whoever has `vault:write` can point a service at another address, and Loom then sends its keys there. Give it only to people who may know the keys, and [list the allowed hosts](../operate/security.md#where-loom-may-connect-to).

## Who may manage whom

With `callers:manage`, you can create and change callers, but none that may do more than you. Loom compares three things:

- **Scopes:** the caller has none that you lack.
- **Services:** if you are limited to certain services, the caller is limited to some of these.
- **End date:** if your token ends, the caller's ends no later.

Otherwise the answer is `forbidden`. With `platform:admin`, there is no such limit.

## The first administrator

`LOOM_ADMIN_TOKEN` is the token of a caller that is not in the database. Its ID and its name are `bootstrap`, and its role is `platform_admin`. It is meant for creating the first real callers. After that, [take it away](../guides/callers.md#replace-the-first-token).
