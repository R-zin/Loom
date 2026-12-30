---
title: Design decisions
description: What was decided, what was given up for it, and when to decide otherwise.
weight: 30
keywords: [why, trade-offs, alternatives]
---
Every one of these decisions has a price. If you think about changing Loom, or about not using it, start here.

## Counters stay in memory

Quotas, rests and breakers are in the memory of each process, and nowhere else.

- **Why:** a request does not have to ask a shared store first. There is nothing more to run, and nothing more that can fail.
- **The price:** several processes count separately, so that each has to get [a part of the quota](../operate/production.md#run-more-than-one). A restart forgets everything.
- **Decide otherwise if** you need so many processes that the parts become too small. Then a shared counter, in Redis for example, is worth the way there.

## Requests hardly touch the database

Each process has a copy of the configuration in memory. It renews the copy when that is more than five seconds old.

- **Why:** nearly all requests are answered without a query, and an outage of the database does not stop Loom.
- **The price:** a change needs up to five seconds to reach all processes. During an outage, a caller whom you have just locked out can go on for up to five minutes.
- **Decide otherwise if** a caller has to be locked out everywhere within the same second.

## Every secret has its own data key

A key is encrypted with a random data key, and that one with the master key. Both are tied to the entry in the database that they belong to.

- **Why:** to replace the master key, Loom only has to encrypt the short data keys again. If somebody swaps two entries in the database, both become useless.
- **The price:** without the master key, all keys are lost. And it is in the environment of the process: whoever can read that and the database has everything.
- **Decide otherwise if** you have a service that keeps master keys, such as a cloud KMS. The interface `KeyWrapper` in `internal/vault` is the place to connect it.

## An operation is data, not code

An operation is a JSON document. It cannot compute anything.

- **Why:** it can be checked before it is used, and created while Loom runs, even by a caller whom nobody trusts. No code of others ever runs inside Loom.
- **The price:** what an API wants computed does not fit, such as a signature over each request, or a file that is uploaded in parts.
- **Decide otherwise if** many of your APIs need that. Until then, a small program between Loom and that API helps.

## HTTP 200 means that the API has answered

The status of the API is a field in the answer. Every other HTTP status comes from Loom.

- **Why:** your program can tell a missing item from a missing operation, and Loom's own limit from the provider's.
- **The price:** it has to look at two places. And a tool that only watches HTTP statuses takes a 500 of the API for a success.
- **Decide otherwise with** [streams](../reference/route-api.md#streams) and [pass-through](../guides/passthrough.md), which hand on the answer as it is.

## Only what can do no harm is repeated

After a failure, nobody knows whether the API has done what it was asked. So Loom repeats `GET`, `HEAD`, `PUT` and `DELETE`, but not `POST` and `PATCH`.

- **Why:** an order that arrives twice is worse than one that fails.
- **The price:** some failures reach your program that a second try would have hidden.
- **Decide otherwise with** `idempotent` in the operation, or an [idempotency key](../guides/calling.md#send-something-only-once), if the API honors one.

## Agents have no session

Every message of the Model Context Protocol stands alone.

- **Why:** any process can answer it, and a restart interrupts nobody.
- **The price:** Loom cannot tell an agent that there are new tools. The agent finds out when it asks again.
- **Decide otherwise if** your agents run for hours while their tools change.

## Loom does not translate

A request for one API is not turned into one for another, not even if both do nearly the same.

- **Why:** a translation is always a step behind both sides, and it hides what makes them different.
- **The price:** if you change the provider, you change your operations, and maybe your code.
- **Decide otherwise if** changing between providers of language models is what you mainly want. There are gateways that are made for this.

## One program, and SQLite to begin with

The console, the server and the database engine are one file.

- **Why:** you can try Loom within a minute, and run it for good on one small machine.
- **The price:** with SQLite, it stays at one process.
- **Decide otherwise as soon as** you want a second one. Then [use PostgreSQL](../operate/production.md#run-more-than-one).
