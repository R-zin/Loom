---
title: Key states
description: What each state of a key means, and what ends it.
weight: 80
keywords: [status, cooldown, circuit breaker]
---
The status of a service says for each of its keys whether Loom can use it at this moment, and if not, why:

```bash
curl -sS $LOOM/admin/v1/services/acme/status -H "$ADMIN" | jq '.keys[0]'
```

```json {output=true}
{
  "key_id": "key_odq5aaovstu6v2tz2nc2k5sxqd",
  "label": "key-1",
  "state": "ready",
  "in_flight": 0,
  "health": 1,
  "headroom": 1
}
```

| Field | Meaning |
| --- | --- |
| `key_id`, `label` | Which key it is |
| `state` | `ready`, or [what keeps it out](#states) |
| `until` | When that ends. It is missing if the key is ready, or if nobody can know |
| `in_flight` | How many requests are under way with it |
| `health` | From 0 to 1. Every failure and every 429 halves it, and every success makes up for a part of that |
| `headroom` | From 0 to 1: the part of the `burst` that is left. Without a quota it is always 1 |

Only the strategy `weighted_round_robin` looks at `health` and `headroom`. It gives less to a key whose values are low.

If more than one thing keeps a key out, `state` names one of them, and `until` is the end of the longest.

## States

| State | Meaning | What ends it |
| --- | --- | --- |
| `ready` | Loom can use the key | |
| `throttled` | The `rate_limit` in its `quota` allows no request right now | Time. If the limit is 60 per minute, one second is enough for the next request |
| `busy` | As many requests are under way as its `max_in_flight` allows | The end of one of them |
| `rate_limited` | The API has refused it with 429, with 402, or with a 403 that speaks of a limit | The time that the API has named. If it has named none: `cooldown.default`, and twice as long after each further refusal |
| `quota_exhausted` | The API has answered, and said that this was the last request for now | The time that the API has named |
| `unavailable` | The API has answered with a status from 500 on, and with `Retry-After` | The time that the API has named |
| `circuit_open` | Too many requests in a row have failed, with this key or at its address | A pause of `breaker.open_for`. Then a single request tries it. If that fails too, the pause is twice as long |
| `auth_rejected` | The API has answered 401 as often in a row as `cooldown.auth_failures` allows | `cooldown.auth_quarantine`, or at once a [new secret](../operate/rotation.md#replace-a-key-of-an-api) |
| `disabled` | Somebody has set its `status` to `disabled` | Somebody sets it to `active` |
| `expired` | Its `expires_at` has passed | Somebody sets a later date |

No rest is longer than `cooldown.max`, even if the API asks for more. The [policy](service.md#policy) lists the defaults of all these settings.

## Good to know

- **Each process has its own view.** If several run, the status is that of the process that has answered.
- **A restart forgets all states** except `disabled` and `expired`. Every key is ready then, until the API says otherwise.
- **A new secret starts afresh.** With `rotate`, the state of the key ends at once, even if the secret is the same as before. A change of `auth` or `quota` does not have that effect.
- **Loom does not test keys on its own.** A key that the API has revoked is `ready` until a request uses it.

[How Loom picks a key](../internals/picking-a-key.md) shows what follows from the states.
