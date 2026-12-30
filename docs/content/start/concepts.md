---
title: Concepts
description: The four things you create in Loom, what happens to a request on its way through, and what Loom does not do.
weight: 20
keywords: [introduction, overview, glossary, tenant]
---
Loom stands between your code and the APIs that it calls. Your code no longer needs their keys, because Loom signs the requests.

{{< place >}}

## The four things you create

**A service** is an API. It has a name such as `acme`, a base URL, a way in which it takes its keys, and a policy with limits, timeouts and rules for repeating requests.

**A key** is one credential of a service. All keys of a service form its pool, and Loom picks one of them for each request. A key can have a quota of its own, a weight and an end date.

**An operation** is one request that the service offers: a method, a path, and JSON Schemas for what may be sent. It can also say which parts of the answer you want. Your code names the operation and gives the parameters. It never puts a URL together.

**A caller** is whoever uses Loom: an application, a person or an AI agent. It has a token, a role that says what it may do, and a list of the services that it may use.

You create all four while Loom runs, through its [admin API](../reference/admin-api.md) or in its [console](../guides/console.md). Loom keeps them in its database. Every process of Loom looks for changes every five seconds, so no restart is needed.

If several teams or customers share one Loom, each can be a **tenant** with services and callers of its own. See [Keep teams apart](../guides/callers.md#keep-teams-apart).

## What happens to a request

1. **Loom looks at who asks.** The token belongs to a caller, which needs a role that may call operations, and this service on its list.
2. **It checks what is asked.** Every parameter has to fit the schemas of the operation. If one does not, the answer names the field, and the API never hears of it.
3. **It builds the request** from the checked values and encodes each for its place, so that no value can reach another path or add a header.
4. **It picks a key.** Keys that rest, are busy or have used up their quota are passed over. The strategy of the service chooses among the others.
5. **It signs the request and sends it**, but only to a host that is allowed.
6. **It learns from the answer.** After a `429` the key rests for as long as the API says, and the request moves on to another key. After a failure it is repeated, if that can do no harm.
7. **It returns the answer.** If you asked for certain parts, you get these. Should the API repeat a key in its answer, Loom removes it.
{.steps}

Your code sees one call and one answer. The list `attempts` in the answer tells which keys were tried.

## Two kinds of failure

If the API has answered, Loom answers with HTTP `200` and puts the status of the API into the field `status`. So an item that does not exist arrives as `"status": 404`. Any other HTTP status is an error of Loom, with a [code](../reference/errors.md) that your program can act on.

Two answers of the API do not reach you, because Loom deals with them: a `401` and a `429` make it take another key. Only if no key helps, you get an error of Loom, `credentials_rejected` or `rate_limited`. [Call Loom from code](../guides/calling.md) shows what to check.

## What Loom does not do

- **It does not translate.** The API gets the body that you send, in the format of that API. Loom does not turn a request for one provider into one for another.
- **It does not count tokens or money.** Quotas count requests, by time and by how many are under way.
- **It does not cache.** Every call goes to the API. The one exception is a call that you repeat with the same [idempotency key](../guides/calling.md#send-something-only-once).
- **It does not share its counters.** Two processes of Loom use the same keys but count separately, so [give each a part of the quota](../operate/production.md#run-more-than-one).
- **It does not make you exempt from a provider's rules.** A pool is meant for keys that you may use together. Whether several accounts are allowed is up to the provider.

## Words you will meet

| Word | Meaning |
| --- | --- |
| Pool | All keys of a service |
| Provider | Whoever runs the API that a service stands for |
| Upstream | The API, seen from Loom. Error codes and metrics use this word |
| Descriptor | The JSON that describes an operation |
| Projection | The list of the parts that you want from an answer |
| Tool | An operation that AI agents can use |
