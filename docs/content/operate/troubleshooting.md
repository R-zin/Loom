---
title: Troubleshooting
description: Where to look first, and what is usually behind the most common problems.
weight: 60
keywords: [debug, help, faq, does not work]
---
Three places explain most problems. Look at them in this order:

1. **The answer.** `error.code` and `error.message` name the cause, and `error.details` the field that is wrong. [Error codes](../reference/errors.md) lists them all with their remedies.
2. **The state of the keys**, in the console or with this command:

   ```bash
   curl -sS $LOOM/admin/v1/services/acme/status -H "$ADMIN" \
     | jq -c '.keys[] | {label, state, until}'
   ```

   ```json {output=true}
   {"label":"key-1","state":"ready","until":null}
   {"label":"key-2","state":"ready","until":null}
   {"label":"key-3","state":"ready","until":null}
   ```
3. **The log.** Search it for the `request_id` of the answer, as shown under [Monitoring](monitoring.md#logs).
{.steps}

## Loom does not start

Loom says why, and ends. These are the most common reasons:

| Message | What to do |
| --- | --- |
| `LOOM_MASTER_KEYS is required` | Create one with `loom keygen`, and set the variable |
| `master key "k1" must be 32 base64-encoded bytes` | A part of the key is missing. Copy it again, with the name and the colon in front |
| `duplicate master key "k1"` | Two keys have the same name. Rename the new one, as long as nothing is encrypted with it |
| `address already in use` | Another program has the port. Choose another one with `LOOM_ADDR` or `LOOM_OPS_ADDR` |
| `unable to open database file` | The folder does not exist, or Loom may not write to it |
| `failed to connect to …` | PostgreSQL does not run yet, or the address is wrong |
| `database is at version 4 but this binary only knows 3` | A newer version of Loom has used this database. Use that version, or [restore a backup](backup.md#restore-a-backup) |

## Loom answers `unauthorized`

The header has to be `Authorization: Bearer loom_…`. If it is, the token has been replaced, or its caller is disabled, deleted or past its end date. This tells whom a token belongs to:

```bash
curl -sS $LOOM/admin/v1/me -H "$APP" | jq -c '{name, role, services}'
```

```json {output=true}
{"name":"web-app","role":"client","services":["acme"]}
```

## The API refuses a key that is right

Loom answers `credentials_rejected`, or the state of the key is `auth_rejected`. Often the key is fine, but Loom sends it in the wrong way: as a bearer token, for example, where the API wants a header of its own. Compare the `auth` of the service with the documentation of the API: [Say how the API takes its key](../guides/services.md#say-how-the-api-takes-its-key) lists the ways.

When you have corrected it, [rotate the key](rotation.md#replace-a-key-of-an-api), even if the secret stays the same. Otherwise it may rest for up to five more minutes.

If the log says `cannot decrypt secret`, the master key is not the one that the key was encrypted with. See [Restore a backup](backup.md#restore-a-backup).

## Loom answers `rate_limited` too early

Look for `attempts` in the error. If there are none, Loom has not asked the API at all, because your own quotas were used up:

- **The `burst` is small.** By default it is a tenth of `requests`. With 60 requests per minute, six may go at once, and then one per second. Raise it, or let calls wait with `max_wait`. [Quotas](../guides/keys.md#set-a-quota) explains both.
- **The service has a `rate_limit` in its policy**, which holds for all keys together.

If there are attempts with the status 429, the provider allows less than you think. Some providers also count tokens or money, which Loom does not see. It then follows what the API says in its answers.

## The provider says that you exceed its limit

- **Several processes run.** Each counts for itself. [Give each a part of the quota](production.md#run-more-than-one).
- **Something else uses the same key**, such as a program that does not go through Loom yet.
- **Loom has been restarted.** It then begins with a full quota.
- **Loom's quota is as high as the limit, and there is a `burst` on top.** In one window, up to `requests` plus `burst` can go out.

## Loom is slower than the API

`attempts` says how long each try took, and `duration_ms` how long all of it took. What lies between is waiting: for a key to become free, if you have set `max_wait`, or before a repeated try. If one try alone takes long, it is the API. With [hedging](../guides/resilience.md#hedging), Loom asks a second time when an answer is slow.

## Loom answers `egress_blocked`

The address of the service is not one that Loom may connect to: it is private, or has no TLS, or is missing in `LOOM_EGRESS_HOSTS`. [Security](security.md#where-loom-may-connect-to) shows how to allow it.

## A stream arrives all at once

Something between Loom and your program collects the answer first. In nginx, that is `proxy_buffering`. See [Put TLS in front](production.md#put-tls-in-front). Ask Loom directly to be sure. If the stream is in one piece there, too, `"stream": true` is missing in the request.

## An agent does not see a tool

- The operation has no `tool`. Only operations with a description for agents [become tools](../guides/agents.md#turn-an-operation-into-a-tool).
- The caller may not use the service. Look at its `services`.
- The agent still has the old list. It may keep that for a minute, and many programs ask only once, when they start.
- The log says `tool left out`. Then the line has the reason.

## A change has no effect

If several processes run, each looks for changes every five seconds. If you have used `PUT`, remember that it replaces everything: what you left out is back at its default. [Change a service](../guides/services.md#change-a-service) shows how to change a single setting.

## The console asks for a token again

It keeps the token only for one browser tab, and forgets it when you close that tab. That is on purpose.
