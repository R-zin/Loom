---
title: Quickstart
description: Start Loom with a fake API behind it, call the API through three keys, and see what happens when they are used up. This takes about ten minutes, most of them for the first build.
weight: 10
keywords: [tutorial, getting started, example]
---
You need Docker with Compose, `git`, `make`, `openssl`, `curl` and `jq`.

## Start Loom

```sh
git clone https://github.com/R-zin/Loom.git && cd Loom
make up
```

When this has finished, four containers run: Loom, PostgreSQL for its data, Prometheus for its metrics, and a fake API for trials. The fake API knows three keys and allows each of them five requests in ten seconds. So you can use up keys without paying for them.

`make up` has also written random secrets to the file `.env`. One of them is the token of the first administrator. Load it, and give short names to what the commands below repeat:

```bash
. ./.env
export LOOM=http://127.0.0.1:8080 ADMIN="Authorization: Bearer $LOOM_ADMIN_TOKEN"
```

## Put the API behind Loom

Four things have to be known to Loom before the first call. Each is one request to its admin API.

**A service** says where an API is and how it takes its keys:

```bash
curl -sS $LOOM/admin/v1/services -H "$ADMIN" -d '{
  "name": "acme",
  "base_url": "http://mockupstream:9000",
  "auth": {"type": "bearer"}
}' | jq -c '{id, name, status}'
```

```json {output=true}
{"id":"svc_q7mvd3rkyh2txc5nbwz4gjs6pa","name":"acme","status":"active"}
```

**Keys** are what the API gave you to sign requests with. All keys of a service form its pool:

```bash
for n in 1 2 3; do
  curl -sS $LOOM/admin/v1/services/acme/keys -H "$ADMIN" \
    -d "{\"label\": \"key-$n\", \"secret\": \"demo-key-$n\"}" \
    | jq -c '{id, label, status}'
done
```

```json {output=true}
{"id":"key_zbousopp5eevslkj6s76nkqj5f","label":"key-1","status":"active"}
{"id":"key_fw2nk5tzqy7hxr3mvd6cbj4gse","label":"key-2","status":"active"}
{"id":"key_t3hzyq6mkr4wnvx2dc7pjb5fga","label":"key-3","status":"active"}
```

Loom encrypts them and never shows them again, not even to you.

**An operation** describes one request that the API offers. The schemas say what may be sent, and the projection says which parts of the answer come back:

```bash
curl -sS -X PUT $LOOM/admin/v1/services/acme/operations/get-item -H "$ADMIN" -d '{
  "method": "GET",
  "path": "/v1/items/{id}",
  "request": {
    "path": {"properties": {"id": {"type": "integer", "minimum": 1}}},
    "query": {
      "type": "object",
      "additionalProperties": false,
      "properties": {
        "tag": {"type": "array", "items": {"type": "string"}, "maxItems": 5}
      }
    }
  },
  "response": {
    "projection": {"id": "/id", "title": "/name", "first_tag": "/tags/0"}
  }
}' | jq -c '{name, updated_at}'
```

```json {output=true}
{"name":"get-item","updated_at":"2026-12-29T09:41:07.512308Z"}
```

**A caller** is whoever uses Loom: here a web app that may call operations of this service, and nothing else. Its token is shown this once, so the command puts it straight into `.env`:

```bash
curl -sS $LOOM/admin/v1/callers -H "$ADMIN" \
  -d '{"name": "web-app", "role": "client", "services": ["acme"]}' \
  | jq -r '"LOOM_TOKEN=" + .token' >> .env
. ./.env
export APP="Authorization: Bearer $LOOM_TOKEN"
```

## Call it

The web app names the service and the operation, and gives the parameters. It needs no key of the API and does not know that there are three:

```bash
curl -sS $LOOM/v1/route -H "$APP" -d '{
  "service": "acme",
  "operation": "get-item",
  "params": {"path": {"id": 7}, "query": {"tag": ["new"]}}
}' | jq
```

```json {output=true}
{
  "request_id": "req_l4xw6kitoyb6jhxb4xfgo2uw4i",
  "service": "acme",
  "operation": "get-item",
  "status": 200,
  "headers": {
    "Content-Type": ["application/json"],
    "Date": ["Tue, 29 Dec 2026 09:41:12 GMT"]
  },
  "body": {"first_tag": "new", "id": "7", "title": "Item 7"},
  "attempts": [
    {
      "key_id": "key_zbousopp5eevslkj6s76nkqj5f",
      "status": 200,
      "outcome": "success",
      "duration_ms": 22
    }
  ],
  "duration_ms": 23
}
```

A request that does not fit the schema never gets as far as the API, and costs you nothing there:

```bash
curl -sS $LOOM/v1/route -H "$APP" -d '{
  "service": "acme",
  "operation": "get-item",
  "params": {"path": {"id": "seven"}}
}' | jq
```

```json {output=true}
{
  "error": {
    "code": "validation_failed",
    "message": "the request is invalid",
    "details": [{"field": "path/id", "message": "got string, want integer"}],
    "request_id": "req_c5xrn2ykq7vtmh4zwd3bgj6psi"
  }
}
```

## Use up the keys

One key would refuse the sixth request within ten seconds. Three keys serve fifteen. After that Loom answers `429` itself and leaves the API alone until the first key may be used again:

```bash
sleep 10  # until the calls above no longer count
for i in $(seq 18); do
  curl -sS -o /dev/null -w "%{http_code} " $LOOM/v1/route -H "$APP" -d '{
    "service": "acme",
    "operation": "get-item",
    "params": {"path": {"id": '$i'}}
  }'
done; echo
```

```text {output=true}
200 200 200 200 200 200 200 200 200 200 200 200 200 200 200 429 429 429
```

Look at the pool right afterwards. Every key rests, and Loom knows until when:

```bash
curl -sS $LOOM/admin/v1/services/acme/status -H "$ADMIN" \
  | jq -c '.keys[] | {label, state, until}'
```

```json {output=true}
{"label":"key-1","state":"rate_limited","until":"2026-12-29T09:41:32Z"}
{"label":"key-2","state":"rate_limited","until":"2026-12-29T09:41:32Z"}
{"label":"key-3","state":"rate_limited","until":"2026-12-29T09:41:32Z"}
```

Loom has learned this from the API, which answered each key's sixth request with a `429`. The web app saw none of these three, because the requests moved on to another key. Had you [told Loom the limit](../guides/keys.md), there would have been no `429` at all.

## See it in the console

Open <http://127.0.0.1:8080/console/> and sign in with the token of the administrator, which this prints:

```sh
grep LOOM_ADMIN_TOKEN .env
```

Select *acme* and run the loop above once more. Each key is a thread that goes slack when the key has to rest. Under *Operations* you can send requests from the browser.

## Clean up

`make down` stops everything and keeps the data, so `make up` continues where you left off. To delete the data as well, run `docker compose down -v`.

## Where to go next

- [Concepts](concepts.md) explains the four things you have just created, and what happens to a request on its way.
- [Connect an API](../guides/services.md) puts one of your own behind Loom.
- [Run Loom in production](../operate/production.md) lists what to do before others depend on it.
