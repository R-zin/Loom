---
title: Services, keys and policies
description: Every field of a service, its policy and its keys, with defaults and limits.
weight: 30
keywords: [fields, auth, strategy, defaults]
---
The guides explain how to [connect an API](../guides/services.md) and how to [manage its keys](../guides/keys.md). This page lists every field.

A duration is a number with a unit: `"250ms"`, `"30s"`, `"5m"`, `"24h"`. A point in time is written like `"2099-01-01T00:00:00Z"`. A name has up to 63 lowercase letters, digits, `.`, `_` and `-`, and starts with a letter or a digit.

## Service

```json service
{
  "name": "acme",
  "description": "Product catalog",
  "base_url": "https://api.acme.example/v2",
  "auth": {"type": "header", "name": "X-Api-Key"},
  "policy": {"timeout": "20s", "max_wait": "5s"}
}
```

| Field | Default | Meaning |
| --- | --- | --- |
| `name` | required | The name by which callers know it. It cannot be changed |
| `description` | none | For people, and for AI agents that use the service. Up to 1024 bytes |
| `base_url` | required | The address that the path of every operation is added to. It has no query and no user name |
| `auth` | `{"type": "bearer"}` | How the API takes its key, see the next section |
| `policy` | see [Policy](#policy) | How Loom treats requests to it |
| `status` | `active` | `disabled` refuses all requests |

Answers also have `id`, `tenant`, `revision`, `created_at` and `updated_at`.

## How the key is sent

| `type` | What Loom sends | More fields |
| --- | --- | --- |
| `bearer` | `Authorization: Bearer KEY` | none |
| `header` | a header of its own, such as `X-Api-Key: KEY` | `name` of the header, and `prefix` for what stands before the key |
| `query` | a parameter in the URL, such as `?api_key=KEY` | `name` of the parameter |
| `basic` | user name and password. The secret is `user:password` | none |
| `none` | nothing. The service still needs one key, without a `secret` | none |

## Policy

All fields are optional, and `0` or `"0s"` stands for the default. Two guides explain them: [quotas](../guides/keys.md#set-a-quota), and [timeouts, tries and pauses](../guides/resilience.md).

| Field | Default | Allowed | Meaning |
| --- | --- | --- | --- |
| `strategy` | `round_robin` | [three values](#strategies) | Which key comes next |
| `rate_limit` | none | a [rate limit](#rate-limit) | A limit for all keys together, if the provider counts per account |
| `max_attempts` | `3` | 1 to 10 | How often a request is tried if it fails. Taking another key after a 401 or 429 does not count |
| `timeout` | `30s` | up to `30m` | How long a request may take, with everything |
| `attempt_timeout` | as `timeout` | up to `30m` | How long one try may take. For a stream: how long it may be silent |
| `max_wait` | `0s` | up to `5m` | How long a request may wait for a free key, as a part of `timeout` |
| `cooldown.default` | `5s` | up to `24h` | How long a key rests after a 429 that names no time. Each further one doubles it |
| `cooldown.max` | `1h` | up to `744h` | The longest rest, even if the API asks for a longer one |
| `cooldown.auth_failures` | `3` | from 1 | After this many 401 in a row, a key is taken out |
| `cooldown.auth_quarantine` | `5m` | up to `744h` | How long it is taken out |
| `breaker.key_failures` | `5` | from 1 | After this many failures in a row, a key pauses |
| `breaker.endpoint_failures` | `10` | from 1 | The same for an address, whichever key was used |
| `breaker.open_for` | `10s` | up to `24h` | How long the pause is. Each further one doubles it |
| `breaker.max_open_for` | `5m` | up to `24h` | The longest pause |
| `hedge.delay` | `0s`, which is off | up to `5m` | After this time without an answer, another key gets the same request |
| `hedge.max` | `1` | 1 to 3 | How many more tries may start like that |
| `max_request_bytes` | `4194304` | up to `268435456` | The largest body of a request |
| `max_response_bytes` | `16777216` | up to `268435456` | The largest body of an answer. Streams have no limit |
| `disable_inline` | `false` | | `true` refuses operations that a caller writes itself |
| `allow_passthrough` | `false` | | `true` allows [pass-through](route-api.md#pass-a-request-through) |

## Strategies

| `strategy` | Which key comes next |
| --- | --- |
| `round_robin` | Each in turn |
| `weighted_round_robin` | Each in turn, but some more often: by their `weight`, by how their last requests went, and by how much of their quota is left |
| `least_in_flight` | The one with the fewest requests under way, in relation to its `weight` |

Whatever the strategy is, keys that rest or have no quota left are passed over. [How Loom picks a key](../internals/picking-a-key.md) has the details.

## Rate limit

A rate limit has the same three fields everywhere: in the `policy` of a service, in the `quota` of a key, and at a caller.

| Field | Default | Meaning |
| --- | --- | --- |
| `requests` | required | How many requests, 1 to 1,000,000,000 |
| `per` | required | In which time, `1ms` to `744h` |
| `burst` | a tenth of `requests` | How many may go at once after a quiet time |

Within any time of the length `per`, no more than `requests` plus `burst` go out. So choose both together, with the [calculator](../guides/keys.md#set-a-quota).

## Key

```json key
{
  "label": "primary",
  "secret": "sk-acme-0123456789abcdef",
  "headers": {"Acme-Version": "2026-01-01"},
  "weight": 1,
  "quota": {
    "rate_limit": {"requests": 90, "per": "1m", "burst": 10},
    "max_in_flight": 8
  },
  "expires_at": "2099-01-01T00:00:00Z"
}
```

| Field | Default | Meaning |
| --- | --- | --- |
| `label` | required | A name for people, once per service. 1 to 128 characters |
| `secret` | required | The key itself, up to 8 KiB. Only `rotate` changes it. With `auth` of the type `none`, leave it out |
| `headers` | none | Up to 16 more headers that are sent with this key. They are encrypted, too, and only `rotate` changes them |
| `auth` | as the service | Another way to send this key |
| `base_url` | as the service | Another address for this key, for example in another region |
| `weight` | `1` | The share of this key with `weighted_round_robin`, 1 to 1000 |
| `quota.rate_limit` | none | What the provider allows this key, as a [rate limit](#rate-limit) |
| `quota.max_in_flight` | none | How many requests may be under way with it at once |
| `status` | `active` | `disabled` takes it out |
| `expires_at` | never | From then on, Loom does not use it. The date can be moved, but not removed |

Answers never have the `secret` or the values of `headers`. They have these fields instead:

| Field | Meaning |
| --- | --- |
| `id`, `service_id` | The IDs of the key and its service |
| `hint` | The last four characters of the secret, if it is long enough for that to be safe |
| `header_names` | The names of the headers that go with it |
| `secret_version`, `rotated_at` | How often the secret has been set, and when last |
| `revision`, `created_at`, `updated_at` | How often the key has been changed, and when |
