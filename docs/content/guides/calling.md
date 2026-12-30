---
title: Call Loom from code
description: Send requests, tell errors of Loom from those of the API, and use timeouts, idempotency keys and streams.
weight: 40
keywords: [client, request, http, javascript, sse, cors]
---
There is no library to install. A call is one `POST` with JSON, so a small function in your own code is enough. The ones below are complete. Copy one, and give your program two variables: `LOOM_URL`, such as `http://127.0.0.1:8080`, and `LOOM_TOKEN`, the token of its [caller](callers.md).

## Python

```python
import os

import requests

session = requests.Session()
session.headers["Authorization"] = "Bearer " + os.environ["LOOM_TOKEN"]


class LoomError(Exception):
    """The API has not answered. The code says why."""

    def __init__(self, error):
        super().__init__(f"{error['message']} ({error['request_id']})")
        self.code = error["code"]


def call(service, operation, **params):
    """Returns the status and the body of the API's answer."""
    answer = session.post(
        os.environ["LOOM_URL"] + "/v1/route",
        json={"service": service, "operation": operation, "params": params},
        timeout=40,
    )
    result = answer.json()
    if answer.status_code != 200:
        raise LoomError(result["error"])
    return result["status"], result.get("body")


status, item = call("acme", "get-item", path={"id": 7})
print(item["title"] if status == 200 else f"The API answered {status}")
```

```text {output=true}
Item 7
```

## JavaScript

This works in Node.js, Deno and Bun. It does not work in a web page, because Loom sends no CORS headers, and that is on purpose: every visitor could read the token. Let your server make the call.

```js
const { LOOM_URL, LOOM_TOKEN } = process.env;

class LoomError extends Error {
  constructor({ code, message, request_id }) {
    super(`${message} (${request_id})`);
    this.code = code;
  }
}

// Returns the answer of the API, with its status and body.
async function call(service, operation, params) {
  const answer = await fetch(`${LOOM_URL}/v1/route`, {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${LOOM_TOKEN}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({ service, operation, params }),
    signal: AbortSignal.timeout(40_000),
  });
  const result = await answer.json();
  if (!answer.ok) throw new LoomError(result.error);
  return result;
}

const { status, body } = await call('acme', 'get-item', { path: { id: 7 } });
console.log(status === 200 ? body.title : `The API answered ${status}`);
```

```text {output=true}
Item 7
```

Call Loom from your server, never from a web page. The token is a secret, and Loom does not allow calls from other sites.

## Go

```go
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"
)

var client = &http.Client{Timeout: 40 * time.Second}

// Error means that the API has not answered. Its code says why.
type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s (%s)", e.Message, e.RequestID)
}

// call decodes the body of the API's answer into out and returns its status.
func call(
	ctx context.Context, service, operation string, params map[string]any, out any,
) (int, error) {
	body, err := json.Marshal(map[string]any{
		"service": service, "operation": operation, "params": params,
	})
	if err != nil {
		return 0, err
	}
	url := os.Getenv("LOOM_URL") + "/v1/route"
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv("LOOM_TOKEN"))
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	answer := struct {
		Status int    `json:"status"`
		Body   any    `json:"body"`
		Error  *Error `json:"error"`
	}{Body: out}
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		return 0, err
	}
	if answer.Error != nil {
		return 0, answer.Error
	}
	return answer.Status, nil
}

func main() {
	var item struct{ Title string }
	params := map[string]any{"path": map[string]any{"id": 7}}
	status, err := call(context.Background(), "acme", "get-item", params, &item)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(status, item.Title)
}
```

```text {output=true}
200 Item 7
```

## Check two things

**The HTTP status tells whether the API has answered.** If it is 200, look at `status` in the body: that is what the API said. An item that does not exist arrives as HTTP 200 with `"status": 404`.

**Any other HTTP status is an error of Loom.** It always has a `code` that does not change, so let your program decide by that and not by the message:

| `code` | What your program should do |
| --- | --- |
| `rate_limited`, `caller_rate_limited`, `upstream_unavailable` | Wait for as many seconds as the header `Retry-After` says, or a few if it is missing. Then send the call again |
| `upstream_timeout`, `upstream_unreachable` | Think first. The API may have acted on the request, only its answer is missing. Repeat what does no harm |
| `validation_failed`, `not_found`, `no_keys` and most others | Do not repeat it. Something is wrong in the program or the setup |

Write the `request_id` to your log. It finds the call in the logs of Loom. [Error codes](../reference/errors.md) lists every code.

## Leave retries to Loom

If your code used to wait and try again after a `429` or a `503` of the API, remove that. Loom has already moved to another key, and repeated what may be repeated. Two layers of retries multiply: three times three attempts are nine requests to an API that is in trouble.

If all keys are at their limit, a call can [wait in Loom](keys.md#when-all-keys-are-at-their-limit) instead of failing.

## Choose the timeout

A call takes at most as long as `timeout` in the policy of the service, 30 seconds by default. This covers waiting for a key and every attempt. Give your HTTP client a little more, such as 40 seconds. If it hangs up first, you never learn what went wrong.

A single call can ask for less time:

```bash
curl -sS $LOOM/v1/route -H "$APP" -d '{
  "service": "acme",
  "operation": "get-item",
  "params": {"path": {"id": 7}},
  "timeout": "2s"
}' | jq .status
```

```json {output=true}
200
```

## Send something only once

Loom does not repeat a `POST` once the API may have seen it, because it could create two orders. If the API understands the header `Idempotency-Key`, or if doing it twice is harmless, send that header with a value that is new for every action:

```bash
curl -sS -X PUT $LOOM/admin/v1/services/acme/operations/create-message \
  -H "$ADMIN" -d '{
    "method": "POST",
    "path": "/v1/messages",
    "request": {"body": {"type": "object", "required": ["model", "prompt"]}}
  }' | jq -c .name

for attempt in 1 2; do
  curl -sS $LOOM/v1/route -H "$APP" -H "Idempotency-Key: confirm-order-4711" -d '{
    "service": "acme",
    "operation": "create-message",
    "params": {"body": {"model": "small", "prompt": "Confirm order 4711"}}
  }' | jq -c '{body, replayed}'
done
```

```json {output=true}
"create-message"
{"body":{"model":"small","output":"You said: Confirm order 4711"},"replayed":null}
{"body":{"model":"small","output":"You said: Confirm order 4711"},"replayed":true}
```

Three things follow from it:

- Loom passes the key on to the API, and may now repeat the request after a failure.
- If your program sends the same call again, because it crashed or lost the connection, it gets the answer to the first one. The API is not asked again. Such an answer has `"replayed": true`.
- The same key with other parameters is refused with `idempotency_mismatch`, because that is a mistake.

Answers are kept for 24 hours in the memory of the process. They do not survive a restart, and other processes do not know them. If two orders would be a disaster, the API itself has to support idempotency keys.

## Receive a stream

APIs that answer piece by piece, such as language models, use server-sent events. With `"stream": true` Loom hands over each piece as it arrives:

```bash
curl -sS -N $LOOM/v1/route -H "$APP" -d '{
  "service": "acme",
  "operation": "create-message",
  "params": {"body": {"model": "small", "prompt": "Tell me", "stream": true}},
  "stream": true
}'
```

```text {output=true}
data: {"delta":"Tell"}

data: {"delta":"me"}

data: [DONE]
```

There are two fields with this name here. The inner one is a parameter of this API, the outer one is for Loom.

A streamed answer is that of the API itself, with its status and headers, and not wrapped in JSON. Whether it comes from the API or is an error of Loom, you can tell by the header `X-Loom-Upstream-Status`, which only answers of the API have.

Until the stream begins, Loom can still move to another key. After that it cannot, because you have already seen a part. If the connection to the API breaks, yours is cut off too, so that half an answer never looks like a whole one.

## Files and other binary answers

If the answer is not JSON or text, it is in `body_base64` instead of `body`.
