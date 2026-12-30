---
title: Pass-through and SDKs
description: Use a pool of keys with software that already speaks the API, such as the SDK of a provider.
weight: 80
keywords: [proxy, forward, base url]
---
Sometimes describing operations is not worth it, or not possible: because a program uses the SDK of a provider, or because it uploads files. For these cases Loom can pass requests through as they are. It still picks the key, moves on when one is limited, and hides the keys. But it does not check what is sent.

The examples continue the [quickstart](../start/quickstart.md) and use its variables.

## Allow it

Pass-through is off, and it takes two decisions to switch it on. The service has to allow it, and the caller needs the scope `route:passthrough`:

```bash
curl -sS $LOOM/admin/v1/services/acme -H "$ADMIN" \
  | jq '{description, base_url, auth, policy, status}
      | .policy.allow_passthrough = true' \
  | curl -sS -X PUT $LOOM/admin/v1/services/acme -H "$ADMIN" -d @- | jq -c .policy

curl -sS $LOOM/admin/v1/callers -H "$ADMIN" -d '{
  "name": "chat-app",
  "role": "client",
  "services": ["acme"],
  "scopes": ["route:passthrough"]
}' | jq -r '"CHAT_TOKEN=" + .token' >> .env
. ./.env
```

```json {output=true}
{"allow_passthrough":true}
```

> [!WARNING]
> With pass-through, a caller can do everything that the key may do at the API, including what you have never thought of. Prefer operations wherever you can.

## Send a request

Put `/v1/proxy/` and the name of the service in front of the path. Method, query, headers and body go to the API unchanged, and so does its answer come back:

```bash
curl -sS "$LOOM/v1/proxy/acme/v1/items/7?tag=new" \
  -H "Authorization: Bearer $CHAT_TOKEN" -D headers.txt
grep -i '^x-loom' headers.txt
```

```text {output=true}
{"id":"7","internal_note":"not for clients","name":"Item 7","tags":["new"]}
X-Loom-Attempts: 1
X-Loom-Upstream-Status: 200
```

Loom replaces the header `Authorization` with the key of the API. If a request fails before it reaches the API, the answer is an [error of Loom](../reference/errors.md), and the header `X-Loom-Upstream-Status` is missing.

## Point an SDK at Loom

An SDK works with Loom if you can change its address, and if it sends its key as a bearer token. In place of the key, it gets the token of the caller. For OpenAI, with a service `openai` whose `base_url` is `https://api.openai.com/v1`:

```python {file="With the package openai"}
from openai import OpenAI

client = OpenAI(
    base_url=os.environ["LOOM_URL"] + "/v1/proxy/openai",
    api_key=os.environ["LOOM_TOKEN"],
    max_retries=0,  # Loom does that
)
```

Anthropic's API takes keys in the header `X-Api-Key`, so the service `anthropic` has the `base_url` `https://api.anthropic.com` and the `auth` `{"type": "header", "name": "X-Api-Key"}`. The SDK can send a bearer token instead of a key:

```python {file="With the package anthropic"}
from anthropic import Anthropic

client = Anthropic(
    base_url=os.environ["LOOM_URL"] + "/v1/proxy/anthropic",
    auth_token=os.environ["LOOM_TOKEN"],
    max_retries=0,
)
```

Two settings matter for such APIs:

- **Time.** Language models may take minutes. Raise `timeout` in the policy of the service, for example to `10m`. For a stream it only covers the time until the stream begins.
- **Size.** Requests may have 4 MiB and answers 16 MiB. For files and images raise `max_request_bytes` and `max_response_bytes`, and for requests of more than 32 MiB also `LOOM_MAX_BODY_BYTES`.

## What is different from operations

- Nothing is checked or shaped, and the audit trail shows `passthrough` instead of the name of an operation.
- `POST` and `PATCH` are repeated after a failure only if they carry an `Idempotency-Key`. They still move to another key after a `429` or `401`.
- The answer has the status of the API, not a 200 with the status inside.
- Loom reads the whole request before it sends it, so that it can move to another key. Very large uploads therefore take memory.
- Headers that carry identity or routing, such as `Cookie` and `X-Forwarded-For`, are not passed on.
- WebSockets are not supported.
