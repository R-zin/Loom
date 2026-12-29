---
title: Routing API
description: How to call an operation or pass a request through, and what comes back.
weight: 10
keywords: [http api, request, response, idempotency, sse]
---
Two endpoints send requests to an API: `POST /v1/route` calls an [operation](operation.md), and `/v1/proxy` passes on a request as it is. Both need the token of a [caller](roles.md) as `Authorization: Bearer TOKEN`. [Call Loom from code](../guides/calling.md) shows how to use them in a program.

## Call an operation

```bash
curl -sS $LOOM/v1/route -H "$APP" -d '{
  "service": "acme",
  "operation": "get-item",
  "params": {"path": {"id": 7}},
  "timeout": "5s"
}' | jq
```

```json {output=true}
{
  "request_id": "req_3x7m2vhbqkfz6tq4ydnc5sjwpa",
  "service": "acme",
  "operation": "get-item",
  "status": 200,
  "headers": {
    "Content-Type": ["application/json"],
    "Date": ["Tue, 29 Dec 2026 09:41:12 GMT"]
  },
  "body": {"first_tag": null, "id": "7", "title": "Item 7"},
  "attempts": [
    {
      "key_id": "key_odq5aaovstu6v2tz2nc2k5sxqd",
      "status": 200,
      "outcome": "success",
      "duration_ms": 21
    }
  ],
  "duration_ms": 21
}
```

The body of the request is JSON with these fields:

| Field | Meaning |
| --- | --- |
| `service` | The name of the service. Required |
| `operation` | The name of one of its operations |
| `schema` | A whole [operation](operation.md) without `tool`, instead of the name of one. The caller needs the scope `route:inline`, and the service must not have `disable_inline` |
| `params` | What to send, in up to four parts: `path`, `query`, `headers` and `body` |
| `timeout` | Ends the request sooner than the policy of the service would |
| `idempotency_key` | The same as the header `Idempotency-Key`, [see below](#send-something-only-once) |
| `stream` | With `true`, the answer arrives as the API sends it, [see below](#streams) |

And these headers:

| Header | Meaning |
| --- | --- |
| `Authorization` | `Bearer` and the token of a caller. Required |
| `Idempotency-Key` | 1 to 255 visible ASCII characters, [see below](#send-something-only-once) |
| `X-Request-ID` | An ID of your own for this request: up to 64 letters, digits, `.`, `_` and `-` |
| `traceparent` | The trace that this request belongs to, as defined by W3C |
| `X-Loom-Tenant` | Another tenant than that of the caller. Only with the scope `platform:admin` |

## The answer

If the HTTP status is 200, the API has answered, and the body has these fields. Any other HTTP status is an [error of Loom](errors.md). One of them is what you get if the API answers 401 or 429 to every key.

| Field | Meaning |
| --- | --- |
| `request_id` | Your `X-Request-ID`, or a new ID. The [log](../operate/monitoring.md#logs) has it too |
| `service`, `operation` | What was called. With a `schema`, there is no `operation` |
| `status` | The HTTP status of the API |
| `headers` | The headers of the API, each with a list of values. `Set-Cookie` and those that concern the connection are missing |
| `body` | The body: JSON as it is, any other text as a string. If the operation has a `projection`, only those fields |
| `body_base64` | Instead of `body`, if it is neither JSON nor text |
| `attempts` | The tries, in the order in which they ended, [see below](#attempts) |
| `duration_ms` | How long all of it took, in milliseconds |
| `replayed` | `true` if the answer comes from memory, because of the idempotency key |

The header `X-Loom-Upstream-Status` repeats the status of the API, and `X-Request-ID` the ID.

## Attempts

| Field | Meaning |
| --- | --- |
| `key_id` | The key that signed this try |
| `status` | The HTTP status of the API. It is missing if there was no answer |
| `outcome` | What the try meant for the key, see below |
| `duration_ms` | How long the try took |
| `hedged` | `true` if it was started because an earlier one was slow |

`outcome` is one of these:

| `outcome` | The API has answered | What Loom does |
| --- | --- | --- |
| `success` | with anything but the following. A 404 is a success, too: the key works | Returns the answer |
| `rate_limited` | with 429 or 402, or with 403 and headers that say that nothing is left | Lets the key rest, and takes another one |
| `auth_failed` | with 401. Or Loom could not decrypt the key | Takes another key |
| `failure` | with 5xx, except 501 and 505. Or the connection failed, or the time was up | Repeats the request, if that can do no harm |
| `canceled` | nothing, before another try was faster or the time was up | Stops the try. It counts neither for the key nor against it |

A try that was canceled does not appear in `attempts`, only in the [metrics](metrics.md).

## Send something only once

With an idempotency key, Loom repeats a request after a failure even if its method is `POST` or `PATCH`, and passes the key on to the API as `Idempotency-Key`. If the same caller sends the same key to the same service again, it gets the first answer again, with `"replayed": true`.

- Loom remembers an answer for 24 hours. It does not remember errors, or answers of the API with a 5xx.
- Each process remembers up to 64 MiB of answers. If there are more, it forgets the one that nobody has asked for the longest.
- If the second request arrives while the first is still under way, it waits for that one's answer.
- The same key with other parameters is refused with `idempotency_mismatch`.

## Streams

With `"stream": true`, the answer is not wrapped. Its status, headers and body are those of the API, and every piece is passed on as soon as it arrives. This suits server-sent events and large downloads. The operation must not have a `projection` or a `schema` for its answer, because Loom would have to wait for the end.

| Header | Meaning |
| --- | --- |
| `X-Loom-Upstream-Status` | The status of the API. If it is missing, the answer is an error of Loom |
| `X-Loom-Attempts` | How many tries it took |
| `X-Upstream-Request-Id` | The `X-Request-ID` of the API, if it has sent one |

Loom can only change to another key before the first piece has arrived. If the API ends a stream halfway, Loom cuts the connection, so that your program does not take a part for the whole.

## Pass a request through

`/v1/proxy/{service}/{path}` sends a request on as it is. It takes `GET`, `HEAD`, `POST`, `PUT`, `PATCH` and `DELETE`. The policy of the service needs `allow_passthrough`, and the caller the scope `route:passthrough`.

```sh
curl $LOOM/v1/proxy/acme/v1/items/7 -H "Authorization: Bearer $LOOM_TOKEN"
```

- **The path** behind the name of the service is added to the `base_url`. It may not contain dot segments or encoded slashes.
- **The query and the body** are passed on unchanged.
- **The headers** are passed on, except those that say who somebody is or concern the connection. The provider's key takes the place of your token.
- **The answer** is that of the API, as with a [stream](#streams).

Quotas, limits and the change to another key work as they do for operations. In the metrics, the operation is called `passthrough`.

## Health

Two addresses need no token:

| Address | Answer |
| --- | --- |
| `GET /healthz` | 200 as long as the process runs |
| `GET /readyz` | 200 `{"status":"ready"}` if Loom can take requests. 503 while it stops, or if the database does not answer |
