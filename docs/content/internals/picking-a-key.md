---
title: How Loom picks a key
description: The rules that decide which key carries a request, when a key rests, and how it comes back.
weight: 20
keywords: [algorithm, load balancing, round robin, weighted]
---
For every try, Loom picks one key of the service. This page has the rules in the order in which they apply. You need them if you want to predict what Loom does, or to explain what it did.

## Which keys come into question

Loom leaves out every key that is not [`ready`](../reference/key-states.md). Then it looks at what this request has been through, and forms three groups:

1. keys that the request has not used yet, at an address that has not failed it
2. keys that it has not used yet
3. keys that it has used

It takes the first group that is not empty. So after a failure, a request goes to another key, and if the keys have different addresses, to another address. A key that the API has refused with 401 does not come back for the same request at all.

If the policy has a `rate_limit`, that has to allow the request first, whatever key it gets.

## Which of them is picked

Now the `strategy` of the policy decides:

- **`round_robin`** takes the keys in turn.
- **`least_in_flight`** takes the key with the fewest requests under way, in relation to its `weight`.
- **`weighted_round_robin`** gives each key a share, which is `weight` × `health` × `headroom`. The last two count for at least 0.05, so that a weak key can prove itself again.

A key with a large share does not get its requests in a row, but spread over time:

{{< weaving keys="key-1 key-2 key-3" caption="The weights are 3, 1 and 1. Of five requests, key-1 signs three, but never more than one after another." >}}
1 | 1 | |
2 | 2 | |
3 | 1 | |
4 | 3 | |
5 | 1 | |
{{< /weaving >}}

Then Loom reserves what the request needs from the key: a place under `max_in_flight`, and one request of its quota. If another request was faster, it takes the next key.

## If no key is ready

Without `max_wait`, the request fails at once, with `rate_limited` or `upstream_unavailable`. With it, the request waits. It goes on as soon as a key is ready again, or as another request gives its place back.

If even the first key comes back later than `max_wait` allows, there is no point in waiting. Then the request fails at once, too, and `Retry-After` says when to come back.

## What an answer means

| The API answers | For the key | For the request |
| --- | --- | --- |
| 429 or 402, or 403 with `Retry-After` or with no requests left | It rests | It goes to another key. This does not count as a try |
| 401 | After the third one in a row, it is taken out for 5 minutes | It goes to another key. This does not count as a try |
| 500 or above, except 501 and 505 | One more failure. With `Retry-After`, it rests | It is tried again, if that can do no harm, up to `max_attempts` |
| not at all, or too late | One more failure | the same |
| anything else, even 404 | It is fine. Its failures are forgotten | It is done |

Between tries after a failure, Loom waits for 50 milliseconds at first, twice as long each further time, and never more than a second. It shortens each wait at random by up to a half, so that requests that failed together do not come back together.

A try that Loom gives up itself says nothing about the key. This happens to the slower one of two [hedged](../guides/resilience.md#hedging) tries.

## How long a key rests

The API decides, if it says so. Loom understands these headers:

| Header | When Loom looks at it |
| --- | --- |
| `Retry-After` | in answers that refuse a request, and in failures |
| `X-RateLimit-Reset`, `RateLimit-Reset`, `X-RateLimit-Reset-Requests` | if the header that goes with it, `X-RateLimit-Remaining` for the first one, says 0. This also counts in a good answer: the key rests before the first 429 |

The time may be a number of seconds, a point in time, or a duration such as `6m0s`.

If the API names no time, the key rests for `cooldown.default`, 5 seconds. Each further refusal doubles that, up to `cooldown.max`. A good answer sets it back. Answers to requests that were under way at the time of the refusal say nothing new, and do not double it.

A rest can only get longer. An old answer that arrives late never ends it early.

## When a key or an address keeps failing

A breaker counts failures in a row, for each key and for each address. After 5 failures of a key, or 10 at an address, it opens: that key, or all keys at that address, pause for 10 seconds.

Then exactly one request may try. If it fails, the next pause is twice as long, up to 5 minutes. Any other answer ends the pause, even a 404 or a 429, because the API is alive.

Keys share an address unless they have a `base_url` of their own.

## How a quota is spread

A `rate_limit` lets `burst` requests through at once, and after that one request every `per` ÷ `requests`. With 60 requests per minute and a `burst` of 6, that is six at once and then one per second. Time without requests fills the burst up again.

So within any time of the length `per`, at most `requests` plus `burst` go out. The [calculator](../guides/keys.md#set-a-quota) finds a pair that fits the provider's limit.

This is known as GCRA. It needs one number per key, which can be changed without a lock, and so costs next to nothing.
