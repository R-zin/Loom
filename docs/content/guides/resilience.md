---
title: Failover, retries and hedging
linkTitle: Failover and retries
description: What Loom does when a key is limited, an API breaks or an answer takes too long, and how to change it.
weight: 50
keywords: [fallback, circuit breaker, backoff, timeout, outage]
---
All of this works without any setting. This page explains what happens by default, and which part of the policy to change if you want something else.

## Moving to another key

{{< weaving keys="key-1 key-2 key-3" caption="Ten requests from top to bottom. The fifth finds that key-2 is at its limit, so key-3 signs it. Meanwhile key-2 rests, and comes back when the API allows it again." >}}
1 | 1 | | 200
2 | 2 | | 200
3 | 3 | | 200
4 | 1 | | 200
5 | 2 3 | | 200
6 | 1 | 2 | 200
7 | 3 | 2 | 200
8 | 1 | 2 | 200
9 | 1 | | 200
10 | 2 | | 200
{{< /weaving >}}

Loom reads each answer of the API and draws two conclusions: one for the key, and one for the request.

| The API answers | The key | The request |
| --- | --- | --- |
| `2xx`, `3xx` or a `4xx` such as `404` | works | is answered. A `404` is an answer like any other |
| `429`, `402`, or `403` with a rate limit in its headers | rests | moves to another key at once |
| `401` | rests after the third time in a row | moves to another key at once |
| `5xx`, or no answer at all | is used less, and rests after the fifth time in a row | is repeated, if that can do no harm |

Moving to another key after a `429` or `401` is always safe, because the API has refused the request without acting on it. So Loom tries as many keys as there are, and your code notices nothing.

How long a key rests is up to the API: Loom understands `Retry-After` and the usual rate limit headers. If the answer says nothing, the rest takes 5 seconds, and twice as long each time it happens again, up to an hour. Some APIs announce in a successful answer that nothing is left. Then the key rests before it is refused.

## Repeating after a failure

After a `5xx` or a broken connection, nobody knows whether the API has acted on the request. So Loom only repeats what can do no harm:

| Request | Repeated? |
| --- | --- |
| `GET`, `HEAD`, `PUT`, `DELETE` | Yes, unless the operation says `"idempotent": false` |
| `POST`, `PATCH` | No, unless the operation says `"idempotent": true` |
| Anything with an [idempotency key](calling.md#send-something-only-once) | Yes |
| Anything that was never sent, because no connection came about | Yes |

There are up to three attempts, with a short pause between them that grows and varies. Each prefers a key, and if possible an address, that has not failed yet. If all fail, you get the last answer of the API:

```bash
curl -sS $LOOM/v1/route -H "$ADMIN" -d '{
  "service": "acme",
  "schema": {"method": "GET", "path": "/v1/status/{code}"},
  "params": {"path": {"code": 503}}
}' | jq -c '{status, body}, (.attempts[] | {status, outcome})'
```

```json {output=true}
{"status":503,"body":{"status":503}}
{"status":503,"outcome":"failure"}
{"status":503,"outcome":"failure"}
{"status":503,"outcome":"failure"}
```

The fake API of the quickstart answers `/v1/status/{code}` with any status you like, so you can try what your program does.

## When an API is down

Repeating does not help an API that is down. After 10 failures in a row at one address, Loom stops calling it for 10 seconds. Calls then fail at once with `upstream_unavailable`, instead of keeping your users waiting. After the pause one request tries again. If it works, all others follow. If not, the next pause is twice as long, up to 5 minutes.

The same happens to a single key after 5 failures in a row.

## Hedging

Some APIs answer nine requests in 200 milliseconds and the tenth in three seconds. With hedging, Loom does not wait for the slow one. After a delay it sends the same request with another key, and takes the answer that arrives first:

```json policy
{"hedge": {"delay": "800ms"}}
```

Take a delay that nine out of ten answers beat. Then only every tenth request costs a second one. Loom hedges only what may be repeated, never waits for a free key to do so, and stops the slower request as soon as it has an answer.

It is off by default, because it uses more of your quota.

## Settings for common cases

These go into the `policy` of a service. Remember that [`PUT` replaces the service](services.md#change-a-service).

**Somebody is waiting for the answer.** Give up on a slow attempt early, so that there is time for another one:

```json policy
{"timeout": "8s", "attempt_timeout": "3s", "max_wait": "1s"}
```

**A job that runs at night.** It can wait for a key instead of failing:

```json policy
{"timeout": "10m", "attempt_timeout": "1m", "max_wait": "5m"}
```

**Every request costs money or changes something.** Send each only once. A key that is refused still makes way for the next, because nothing has happened then:

```json policy
{"max_attempts": 1}
```

**The API sends no `Retry-After`, and its limit is per minute.** Let keys rest for that long:

```json policy
{"cooldown": {"default": "1m"}}
```

[Services, keys and policies](../reference/service.md#policy) lists every field with its default. If you want to know exactly how a key is chosen, read [How Loom picks a key](../internals/picking-a-key.md).
