---
title: Move an application over
description: Replace direct calls to an API step by step, compare the answers, and take the keys out of the application.
weight: 90
keywords: [migration, replace, adopt]
---
You can move one call after the other. The application keeps working in between, because the direct way stays open until the end.

1. **Find the calls.** Search the code for the address of the API, for its SDK and for the name of the variable with the key. Note method, path and parameters of each request. Most applications use a handful of operations.
2. **Set up the service and its keys.** [Connect the API](services.md), and add a key to the pool. The one that the application uses now will do for the beginning.
3. **Describe these operations** and no others. Their [schemas](operations.md) can be loose at first. The next step shows what is missing.
4. **Replace one call,** and compare the answers of both ways, as shown below.
5. **Remove what Loom does now:** waiting after a `429`, repeated attempts, the choice between several keys.
6. **Go on with the next call** until none is left.
7. **Take the key out of the application,** and replace it at the provider. It has been in the code, in variables and perhaps in backups, so [rotate it](../operate/rotation.md#replace-a-key-of-an-api) now that only Loom needs to know.
{.steps}

## Before and after

```python {file="Before"}
def get_title(item_id):
    for attempt in range(5):
        answer = requests.get(
            f"https://api.acme.example/v1/items/{item_id}",
            headers={"Authorization": f"Bearer {random.choice(ACME_KEYS)}"},
            timeout=10,
        )
        if answer.status_code != 429:
            answer.raise_for_status()
            return answer.json()["name"]
        time.sleep(2**attempt)
    raise RuntimeError("rate limited")
```

```python {file="After, with call() from the guide Call Loom from code"}
def get_title(item_id):
    status, item = call("acme", "get-item", path={"id": item_id})
    if status != 200:
        raise RuntimeError(f"the API answered {status}")
    return item["title"]
```

The keys, the choice between them, the waiting and the repetition are gone. If the application used to wait for up to half a minute, set `max_wait` in the [policy](../reference/service.md#policy) of the service, so that Loom does.

## Compare the answers

Send the same request both ways and look at the difference. Leave out the projection for this, because it changes the answer on purpose:

```sh
curl -sS https://api.acme.example/v1/items/7 -H "Authorization: Bearer $ACME_KEY" \
  | jq -S . > direct.json
curl -sS $LOOM/v1/route -H "$ADMIN" -d '{
  "service": "acme",
  "schema": {"method": "GET", "path": "/v1/items/{id}"},
  "params": {"path": {"id": 7}}
}' | jq -S .body > loom.json
diff direct.json loom.json && echo same
```

If they differ, or if the call only fails through Loom, compare these:

- **The address.** It is the `base_url` of the service, then the `path` of the operation. Is a `/v2` missing, or there twice?
- **Lists in the query.** Loom sends `tag=a&tag=b`. Some APIs want `tag=a,b`: declare a string.
- **Headers.** Loom sends `Accept: application/json` and `User-Agent: loom`, unless the operation or the key says otherwise. Does the API want a header with its version? It belongs into the `headers` of every key.
- **Default values.** A `default` in a schema is not sent.

## If the application uses an SDK

It can stay, if you can change its address. See [Pass-through and SDKs](passthrough.md#point-an-sdk-at-loom). This is also a good first step: the key leaves the application at once, and you can replace the SDK by operations later, or never.

## Let an agent do it

The [skill for coding agents](coding-agents.md) teaches these steps to an agent. Then you can ask it to move a project over, and look at the result.
