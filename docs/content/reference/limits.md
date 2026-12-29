---
title: Limits
description: Every limit of Loom, and what changes it.
weight: 110
keywords: [performance, benchmark, latency, size, maximum]
---
Most limits exist so that one caller, or one strange answer, cannot bring Loom down. If you reach one, the answer names it.

## Limits that you can change

| What | Default | At most | Change it with |
| --- | --- | --- | --- |
| Body of a request | 4 MiB | 256 MiB | `max_request_bytes` in the [policy](service.md#policy), and `LOOM_MAX_BODY_BYTES`, which is 32 MiB |
| Body of an answer | 16 MiB | 256 MiB | `max_response_bytes` in the policy. Streams have no limit |
| Time for a request | 30 seconds | 30 minutes | `timeout` in the policy |
| Time to wait for a free key | none | 5 minutes | `max_wait` in the policy |
| Tries after failures | 3 | 10 | `max_attempts` in the policy |
| Result of a tool | 48 KiB | 1 MiB | `tool.max_result_bytes` in the [operation](operation.md#fields) |

## Fixed limits

| What | Limit |
| --- | --- |
| Names of services, operations and callers | 63 characters |
| Name of a tool | 64 characters |
| Description of a tool | 1024 characters |
| Label of a key | 128 characters |
| Secret of a key | 8 KiB |
| Additional headers of a key | 16 |
| Services in the list of a caller | 1000 |
| Fields of a projection | 100 |
| Value of a parameter in the path | 1024 bytes |
| JSON Schema | 256 KiB |
| Request to the admin API | 1 MiB |
| Headers of a request to Loom | 64 KiB, within 10 seconds |
| Time to send the body to Loom | 1 minute |
| Headers of an answer of the API | 256 KiB |
| Time to connect to the API | 5 seconds, and 10 for TLS |

## What Loom keeps in memory

| What | How long | How much |
| --- | --- | --- |
| Answers for an [idempotency key](route-api.md#send-something-only-once) | 24 hours | 64 MiB. Beyond that, the ones unused for longest go first |
| Services, operations and keys, for which it looks for changes | 5 seconds | those in use |
| Callers | 5 seconds | those in use |
| Prepared operations | as long as there is room | 128 MiB |

If the database does not answer, Loom goes on with the services and operations that it knows, and for five minutes also with the callers.

## How much Loom can take

On four cores with 2.3 GHz, one process handles about 20,000 requests per second, or 10,000 calls of tools. It needs 26 MB of memory when idle. In practice, the limits of the APIs come first.
