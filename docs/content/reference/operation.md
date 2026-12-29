---
title: Operations
description: Every field of an operation, and the rules for paths, parameters, bodies and answers.
weight: 40
keywords: [fields, schema, template, projection]
---
[Describe operations](../guides/operations.md) shows step by step how to write an operation. This page lists every field and every rule. Loom checks an operation when you save it. If something is wrong with it, the answer is `validation_failed`, and it names the field.

```json operation
{
  "method": "POST",
  "path": "/v1/projects/{project}/tickets",
  "request": {
    "path": {
      "properties": {
        "project": {"type": "string", "description": "Short name of the project"}
      }
    },
    "query": {
      "type": "object",
      "additionalProperties": false,
      "properties": {"notify": {"type": "boolean"}}
    },
    "body": {
      "type": "object",
      "additionalProperties": false,
      "required": ["title"],
      "properties": {
        "title": {"type": "string", "minLength": 1, "maxLength": 200},
        "labels": {"type": "array", "items": {"type": "string"}, "maxItems": 10}
      }
    }
  },
  "response": {"projection": {"id": "/data/id", "url": "/data/links/0/href"}},
  "timeout": "20s",
  "tool": {
    "description": "Opens a ticket. Search for an existing one first.",
    "destructive": false
  }
}
```

## Fields

| Field | Default | Meaning |
| --- | --- | --- |
| `method` | required | `GET`, `HEAD`, `POST`, `PUT`, `PATCH` or `DELETE` |
| `path` | required | The [path](#path), which is added to the `base_url` of the service |
| `request.path` | any values | A JSON Schema for the parameters in the path |
| `request.query` | no query | A JSON Schema for the [query](#query-and-headers) |
| `request.headers` | no headers | A JSON Schema for the [headers](#query-and-headers) |
| `request.body` | no body | A JSON Schema for the [body](#body). Not for `GET` and `HEAD` |
| `request.content_type` | `application/json` | How the body is sent: as another kind of JSON such as `application/merge-patch+json`, or as `application/x-www-form-urlencoded` |
| `response.projection` | the whole body | The [parts of the answer](#answer) that you want |
| `response.schema` | no check | A JSON Schema that a successful [answer](#answer) has to fit |
| `timeout` | as in the policy | A shorter time limit for this operation |
| `idempotent` | `true` for `GET`, `HEAD`, `PUT` and `DELETE`, `false` for `POST` and `PATCH` | Whether Loom may repeat the request after a failure, although the API may have received it |
| `tool` | none | Offers the operation to [AI agents](#as-a-tool) |
| `tool.description` | required | What the tool does and when to use it. 1 to 1024 characters |
| `tool.read_only` | `true` for `GET` and `HEAD` | Whether the tool changes nothing |
| `tool.destructive` | `true`, unless it is read-only | Whether the tool can delete or overwrite something |
| `tool.max_result_bytes` | `49152` | The longest result that an agent gets, up to `1048576` |

## Path

- It starts with `/` and has no query. It may contain letters, digits and ``-._~!$&'()*+,;=:@``. Anything else has to be a parameter.
- `{id}` stands for one value, and may be a part of a segment, as in `/files/{name}.pdf`. `{rest...}` stands for several segments with slashes between them, and has to be the last one.
- The names of parameters have letters, digits, `_` and `-`, and start with a letter or `_`. Each occurs once.
- Every parameter in the path has to be sent, and no other. Its value is a string, a number or a boolean.
- A value cannot leave its place. Loom refuses slashes, backslashes, control characters and the segments `.` and `..`, even if they are percent-encoded. Everything else is encoded. A value may be up to 1024 bytes long.

## Query and headers

- **What has no schema may not be sent.** Without `request.query`, a request with a query is refused.
- **Forbid what you do not list** with `"additionalProperties": false`. Otherwise a misspelled parameter goes to the API.
- **In a query**, a value is a string, a number, a boolean or a list of these. A list becomes a repeated parameter: `tag=a&tag=b`. `null` is refused.
- **In a header**, a value is a string, a number or a boolean.
- **Some headers are never accepted** from a caller, even if the schema allows them. These are the ones that say who somebody is, where a request goes, or how it is packed: `Accept-Encoding`, `Authorization`, `Content-Encoding`, `Content-Type`, `Cookie`, `Forwarded`, `Host`, `Via`, `X-Forwarded-*`, `X-Loom-*`, `X-Real-IP`, and those that replace the method, the path or the connection.

Loom itself sends `Accept: application/json` and `User-Agent: loom`, unless the operation or the key has other values.

## Body

A body has to be sent, unless its schema also accepts `null`. Loom writes the JSON anew from the values that it has checked. So nothing gets past the schema, such as a second field with the same name.

As a form, the body is an object whose values are strings, numbers, booleans or lists of these.

## Answer

`response` only concerns answers with a status from 200 to 299. All others come back as they are.

A **projection** gives a name to each part that you want, and says where it is, as a [JSON Pointer](https://www.rfc-editor.org/rfc/rfc6901):

| Pointer | Gives |
| --- | --- |
| `/name` | the field `name` |
| `/tags/0` | the first element of the list `tags` |
| `/items/*/id` | a list with the `id` of every element of `items`. Elements without one are skipped |
| an empty text | the whole body |

What is missing becomes `null`. A projection has up to 100 fields.

A **schema** refuses an answer that does not fit, with `response_mismatch`. Use it only if a wrong answer is worse for you than none.

Both need an answer in JSON. An API that answers 204 without a body leads to `response_mismatch`, too. And both rule out [streams](route-api.md#streams).

## JSON Schema

- Loom knows the drafts 4, 6, 7, 2019-09 and 2020-12. The last one is the default, and `$schema` selects another.
- `$ref` refers to something within the same schema, usually in `$defs`. Loom loads no files and no URLs. `$dynamicRef` and `$recursiveRef` are not supported.
- `format` is checked if JSON Schema defines it, such as `date-time`, `email`, `uri` and `uuid`. Others, such as `int64` from OpenAPI, have no effect.
- `pattern` uses the syntax of [RE2](https://github.com/google/re2/wiki/Syntax), which knows no look-ahead and no references back.
- `default` has no effect. Loom adds nothing to what the caller sends.
- An error lists up to 20 problems at once.
- A schema may be up to 256 KiB large. Loom also refuses one that would take too much memory or time.

## As a tool

- The name of the tool is that of the service, two underscores, and that of the operation, as in `acme__get-item`. It may have up to 64 lowercase letters, digits, `_` and `-`, and starts with a letter. So an operation whose name has a dot or two underscores cannot be a tool.
- The schemas have to be of the draft 2020-12.
- The properties of `path`, `query`, `headers` and `body` become one list of arguments. If a name occurs in two of them, or if a schema says more than which properties there are, for example with `oneOf`, the arguments are the four parts instead.

[MCP endpoint](mcp.md) says what agents get to see.
