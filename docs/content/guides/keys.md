---
title: Keys and quotas
description: Fill the pool of a service, tell Loom what each key may do, and decide what happens when all of them are busy.
weight: 20
keywords: [rate limit, api key, credentials, pool, weight]
---
The examples continue the [quickstart](../start/quickstart.md) and use its variables.

## Add a key

A command that contains a secret ends up in the history of your shell. So open `.env` in an editor instead, and add a line with the key: `ACME_KEY=demo-key-3` for the demo, or a key of yours. Then load the file and let `jq` put the secret into the request:

```bash
set -a; . ./.env; set +a
jq -n '{label: "billing-team", secret: env.ACME_KEY}' \
  | curl -sS $LOOM/admin/v1/services/acme/keys -H "$ADMIN" -d @- | jq
```

```json {output=true}
{
  "id": "key_hmmge3ayvkhiqdrfpi7wbyt66q",
  "service_id": "svc_cb2n5kgtmx4vhq7ry3wdzjp6fa",
  "label": "billing-team",
  "weight": 1,
  "quota": {},
  "status": "active",
  "secret_version": 1,
  "revision": 1,
  "created_at": "2026-12-29T09:22:25.077274Z",
  "updated_at": "2026-12-29T09:22:25.077274Z",
  "rotated_at": "2026-12-29T09:22:25.077274Z"
}
```

Nobody can read the secret again. If it has at least 20 characters, the answer also has a `hint` with the last four, so that you can tell keys apart.

A good label says whose account a key belongs to. You need that when it has to be replaced.

## Set a quota

Without a quota, Loom learns the limit of a key from the first `429`, and lets the key rest for as long as the API says. That works. But it costs a request each time, and some providers lock accounts that run into their limit too often.

If you know the limit, set it. Loom then paces the requests, so that the API has no reason to refuse any:

```bash
id=$(curl -sS $LOOM/admin/v1/services/acme/keys -H "$ADMIN" \
  | jq -r '.keys[] | select(.label == "billing-team").id')
curl -sS -X PATCH $LOOM/admin/v1/services/acme/keys/$id -H "$ADMIN" -d '{
  "quota": {
    "rate_limit": {"requests": 50, "per": "1m", "burst": 50},
    "max_in_flight": 10
  }
}' | jq -c .quota
```

```json {output=true}
{"rate_limit":{"requests":50,"per":"1m0s","burst":50},"max_in_flight":10}
```

- **`requests`** per **`per`** is the steady rate: here one request every 1.2 seconds.
- **`burst`** is how many may go at once after a quiet time. Without it, it is a tenth of `requests`.
- **`max_in_flight`** is how many requests may be under way at the same time, for APIs that limit that.

No stretch of time as long as `per` ever sees more than `requests + burst`. So the two together must not exceed what the provider allows. This key may send 100 requests a minute.

How to divide it depends on your traffic. A nightly job that sends one request after the other needs a high rate and a small burst, such as 90 and 10. People who open a page with twenty requests need a large burst. Enter your own numbers:

{{< quota >}}

## When all keys are at their limit

Then a call fails with `rate_limited`, and `Retry-After` says when to come back. If your code can wait, let Loom do that. With `max_wait` in the policy of the service, a call queues for up to that long:

```bash
curl -sS $LOOM/admin/v1/services/acme -H "$ADMIN" \
  | jq '{description, base_url, auth, policy, status} | .policy.max_wait = "5s"' \
  | curl -sS -X PUT $LOOM/admin/v1/services/acme -H "$ADMIN" -d @- | jq -c .policy
```

```json {output=true}
{"max_wait":"5s"}
```

A few seconds smooth out peaks. If calls still fail, the pool is too small for the traffic: ask the provider for a higher limit, or add a key.

## When the provider counts per account

More keys only help if the provider counts each key by itself. Many count all keys of an account together. Then set the limit once for the whole service, as `rate_limit` in its policy:

```json policy
{"rate_limit": {"requests": 900, "per": "1m", "burst": 100}}
```

Both kinds can be combined: a limit for each key, and one for all of them.

> [!NOTE]
> Some providers forbid using several accounts to get around a limit. Whether your keys may share the work is a question for their terms, not for Loom.

## Give some keys more of the work

By default the keys take turns. If one belongs to a larger plan, give it a higher `weight`, and choose a strategy that looks at weights:

| `policy.strategy` | Which key comes next |
| --- | --- |
| `round_robin` | All in turn |
| `weighted_round_robin` | In proportion to `weight`, less for keys that recently failed or have little of their burst left |
| `least_in_flight` | The one with the fewest requests under way, in relation to its `weight` |

`least_in_flight` suits APIs whose answers take very different times. [How Loom picks a key](../internals/picking-a-key.md) has the details.

## Take a key out, or let it end

```bash
curl -sS -X POST $LOOM/admin/v1/services/acme/keys/$id/disable -H "$ADMIN" \
  | jq -c '{label, status}'
curl -sS -X POST $LOOM/admin/v1/services/acme/keys/$id/enable -H "$ADMIN" \
  | jq -c '{label, status}'
```

```json {output=true}
{"label":"billing-team","status":"disabled"}
{"label":"billing-team","status":"active"}
```

Requests that are under way finish. If a key ends on a known day, set `expires_at`, and it leaves the pool by itself. To replace a secret, [rotate the key](../operate/rotation.md#replace-a-key-of-an-api): it keeps its label, weight and quota.

## See how the keys are doing

```bash
curl -sS $LOOM/admin/v1/services/acme/status -H "$ADMIN" \
  | jq -c '.keys[] | {label, state, in_flight, health, headroom}'
```

```json {output=true}
{"label":"key-1","state":"ready","in_flight":0,"health":1,"headroom":1}
{"label":"key-2","state":"ready","in_flight":0,"health":1,"headroom":1}
{"label":"key-3","state":"ready","in_flight":0,"health":1,"headroom":1}
{"label":"billing-team","state":"ready","in_flight":0,"health":1,"headroom":1}
```

`health` falls when requests fail, and `headroom` when the burst is used up. [Key states](../reference/key-states.md) explains each `state`. The [console](console.md) shows the same as moving threads.
