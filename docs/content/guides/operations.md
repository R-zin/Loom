---
title: Describe operations
description: Write down which requests an API offers, so that Loom can check them, build them and shape the answers.
weight: 30
keywords: [schema, validation, endpoint, swagger]
---
The examples continue the [quickstart](../start/quickstart.md) and use its variables.

## From the documentation of an API to an operation

Say you read this about an API:

> **POST /v1/messages** answers a prompt. The body is JSON with `model`, which is `small` or `large`, and `prompt`, a text of up to 2,000 characters. Both are required. With `stream` set to true, the answer arrives in pieces.

As an operation, it looks like this. The name is up to you:

```bash
curl -sS -X PUT $LOOM/admin/v1/services/acme/operations/create-message \
  -H "$ADMIN" -d '{
    "method": "POST",
    "path": "/v1/messages",
    "request": {
      "body": {
        "type": "object",
        "additionalProperties": false,
        "required": ["model", "prompt"],
        "properties": {
          "model": {"enum": ["small", "large"]},
          "prompt": {"type": "string", "minLength": 1, "maxLength": 2000},
          "stream": {"type": "boolean"}
        }
      }
    }
  }' | jq -c '{name, updated_at}'
```

```json {output=true}
{"name":"create-message","updated_at":"2026-12-29T09:24:37.92479Z"}
```

Only `method` and `path` are required. Call it to see that it works:

```bash
curl -sS $LOOM/v1/route -H "$APP" -d '{
  "service": "acme",
  "operation": "create-message",
  "params": {"body": {"model": "small", "prompt": "Hello"}}
}' | jq -c '{status, body}'
```

```json {output=true}
{"status":200,"body":{"model":"small","output":"You said: Hello"}}
```

Then make a mistake on purpose. The answer names everything that is wrong:

```bash
curl -sS $LOOM/v1/route -H "$APP" -d '{
  "service": "acme",
  "operation": "create-message",
  "params": {"body": {"model": "tiny", "promt": "Hello"}}
}' | jq -c '.error.details[]'
```

```json {output=true}
{"field":"body","message":"additional properties 'promt' not allowed"}
{"field":"body","message":"missing property 'prompt'"}
{"field":"body/model","message":"value must be one of 'small', 'large'"}
```

Describe only the operations that you use. You can add others at any time.

## Where parameters go

A request has four places for parameters, and each has a schema of its own. A place without a schema may not be used at all, except for the parameters of the path.

| Place | Good to know |
| --- | --- |
| `path` | `{id}` in the path takes one segment, `{rest...}` at the end takes several. A value cannot contain a slash or `..`, so it never leads to another path |
| `query` | An array becomes a repeated parameter: `tag=a&tag=b`. If the API wants `tag=a,b`, declare a string |
| `headers` | For headers that callers may choose, such as `Accept-Language`. Headers for identity and routing, such as `Authorization` or `Cookie`, are refused. A header that is always the same [belongs to the key](services.md#add-headers-that-the-api-wants-every-time) |
| `body` | JSON, or a form with `"content_type": "application/x-www-form-urlencoded"` |

## Write schemas that help

Schemas are ordinary [JSON Schema](https://json-schema.org/learn/getting-started-step-by-step). Three habits make them useful:

- **Add `"additionalProperties": false`** wherever you list `properties`. Without it, a misspelled name passes the check and reaches the API.
- **List what is `required`,** and give limits that the API has as well: `enum`, `minimum`, `maxLength`. A request that breaks them would have failed there too, but only after it had counted against a quota.
- **Write a `description`** for parameters that do not explain themselves. [AI agents](agents.md) read them.

Loom does not fill in a `default`. Send the value, or leave it to the API.

Schemas that belong together share their parts through `$defs`. They cannot refer to files or to other operations:

```json operation
{
  "method": "POST",
  "path": "/v1/orders",
  "request": {
    "body": {
      "type": "object",
      "additionalProperties": false,
      "required": ["ship_to"],
      "properties": {
        "ship_to": {"$ref": "#/$defs/address"},
        "bill_to": {"$ref": "#/$defs/address"}
      },
      "$defs": {
        "address": {
          "type": "object",
          "additionalProperties": false,
          "required": ["street", "city"],
          "properties": {"street": {"type": "string"}, "city": {"type": "string"}}
        }
      }
    }
  }
}
```

## Take only what you need

APIs often answer with far more than you asked for. A `projection` picks the parts that you want and gives them names. On the right are [JSON Pointers](https://www.rfc-editor.org/rfc/rfc6901): `/tags/0` is the first element of `tags`. Loom also understands `*` for every element of a list.

```json operation
{
  "method": "GET",
  "path": "/v1/orders",
  "response": {
    "projection": {
      "ids": "/data/*/id",
      "newest": "/data/0/created_at",
      "next_page": "/links/next/cursor"
    }
  }
}
```

If something is missing in the answer, it is `null`. Only successful answers are shaped. An error of the API arrives as it is, so that you can read what it says.

If your program must never see an answer that looks different from what it expects, add a `schema` to `response`. An answer that does not match is then refused with `response_mismatch`. Use it sparingly, because an API that adds a field or leaves one out will break your calls.

## Say what may be repeated

After a failure, Loom repeats a request only if that can do no harm. By default these are `GET`, `HEAD`, `PUT` and `DELETE`. Correct that where it is wrong:

- A search that uses `POST` only reads, so it gets `"idempotent": true`.
- A `PUT` or `DELETE` that must not run twice gets `"idempotent": false`.

An operation can also have a `timeout` that is shorter than the one of the service. It cannot be longer, so raise the one in the [policy](../reference/service.md#policy) for slow operations.

## Try it before you save it

With `schema` in place of `operation`, an administrator can send a request without storing anything. That is quicker while you are still finding out what the API wants:

```bash
curl -sS $LOOM/v1/route -H "$ADMIN" -d '{
  "service": "acme",
  "schema": {
    "method": "GET",
    "path": "/v1/items/{id}",
    "request": {"query": {"properties": {"tag": {"type": "array"}}}},
    "response": {"projection": {"title": "/name", "tags": "/tags"}}
  },
  "params": {"path": {"id": 7}, "query": {"tag": ["new", "red"]}}
}' | jq -c .body
```

```json {output=true}
{"tags":["new","red"],"title":"Item 7"}
```

Agents that have the role `agent` may do that too. To allow only registered operations for a service, set `disable_inline` in its policy.

## Convert an OpenAPI file

If the provider publishes one, take the operations that you need from it. For more than ten, a small script is worth the effort.

| In OpenAPI | In Loom |
| --- | --- |
| `servers[0].url` | `base_url` of the service, with its path |
| `operationId: getItem` | the name of the operation, in lowercase: `get-item` |
| `parameters` in `path`, `query`, `header` | properties of `request.path`, `request.query`, `request.headers`. If one is `required`, add it to the list `required` there |
| a header with one fixed value | `headers` of every key |
| `requestBody` | `request.body`, and `content_type` if it is a form |
| `$ref: '#/components/schemas/Item'` | `"$ref": "#/$defs/Item"`. Copy `Item`, and all it refers to, into the `$defs` of that schema |
| `nullable: true` | `"type": ["string", "null"]` |
| `exclusiveMinimum: true` with `minimum: 0` | `"exclusiveMinimum": 0` |
| a list with `explode: false` | a string, with "comma-separated" in its `description` |
| `securitySchemes` | `auth` of the service |
| `responses` | nothing, or a `projection` |

`nullable` and the boolean `exclusiveMinimum` only occur in OpenAPI 3.0 and older. Loom takes `nullable` without complaint, but it has no effect.

If you would rather have this done for you, the [skill for coding agents](coding-agents.md) teaches an agent these rules.

## What does not fit

- **File uploads** with `multipart/form-data`, and bodies that are neither JSON nor a form, need [pass-through](passthrough.md).
- **Links in answers,** such as `next` for the following page, lead to the API itself, where your code has no key. Take the page number or cursor out of the link and send it as a parameter.
- **WebSockets** are not supported.

## Change or remove an operation

`PUT` with the same name replaces an operation, and `DELETE` removes it. The new version counts from the next call on. If callers need time to adapt, register it under a new name, such as `create-message-v2`, and delete the old one later.

[Operations](../reference/operation.md) lists every field and rule.
