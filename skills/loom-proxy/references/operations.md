# Describing operations

An operation is registered with `PUT /admin/v1/services/{service}/operations/{name}`. The body replaces what was there.
Loom compiles the schemas at once, so a mistake in them comes back as a 422 that names the field.

- [A complete example](#a-complete-example)
- [The request](#the-request)
- [The response](#the-response)
- [From an OpenAPI file](#from-an-openapi-file)
- [What does not fit](#what-does-not-fit)
- [Tools for AI agents](#tools-for-ai-agents)

## A complete example

```json operation
{
  "method": "POST",
  "path": "/v1/projects/{project}/tickets",
  "request": {
    "path": {"properties": {"project": {"type": "string", "description": "Short name of the project"}}},
    "query": {
      "type": "object",
      "additionalProperties": false,
      "properties": {"notify": {"type": "boolean"}}
    },
    "headers": {
      "type": "object",
      "additionalProperties": false,
      "properties": {"Accept-Language": {"enum": ["en", "de"]}}
    },
    "body": {
      "type": "object",
      "additionalProperties": false,
      "required": ["title"],
      "properties": {
        "title": {"type": "string", "minLength": 1, "maxLength": 200},
        "labels": {"type": "array", "items": {"type": "string"}, "maxItems": 10},
        "assignee": {"$ref": "#/$defs/person"}
      },
      "$defs": {"person": {"type": ["string", "null"], "format": "email"}}
    }
  },
  "response": {"projection": {"id": "/data/id", "url": "/data/links/0/href"}},
  "timeout": "20s",
  "idempotent": false,
  "tool": {
    "description": "Opens a ticket in a project. Search for an existing one first.",
    "destructive": false
  }
}
```

Only `method` and `path` are required. Afterwards, call the operation once with good parameters and once with a bad one.

## The request

- `path` starts with `/` and is appended to the service's `base_url`, whose own path (`/v2`) is kept. It has no query.
- `{id}` takes exactly one segment of the path; a slash or `..` in the value is refused. `{rest...}` takes several.
- `path`, `query`, `headers` and `body` are JSON Schemas, draft 2020-12 unless `$schema` names another. The first three
  describe objects. **A part without a schema may not be sent**, except path parameters, which the template declares.
- `format` is checked for the formats that JSON Schema defines, such as `date-time`, `email` and `uuid`. Others,
  such as OpenAPI's `int64`, are ignored.
- `$ref` works within one schema, with `$defs`. References to files, URLs or other parts of the operation are refused.
- `query` takes scalars and arrays of scalars. An array becomes a repeated parameter. For `filter[name]=x`, use the
  literal property name `"filter[name]"`.
- Clients may not send headers that carry identity, routing or framing, such as `Authorization`, `Cookie`, `Content-Type`
  or `X-Forwarded-For`, even if a schema allows them. Fixed headers belong to the key (`headers`).
- `"content_type": "application/x-www-form-urlencoded"` in `request` sends the body as a form.
- A body is required unless its schema also accepts `null`.
- `idempotent` says whether the request may be repeated after a failure. Without it that is so for GET, HEAD, PUT and
  DELETE. Set it to `true` for a POST that only reads, such as a search.
- `timeout` can only shorten the one in the service's policy. For slow operations, raise that one.

## The response

The body of a 2xx answer goes through `response`; other answers are passed on as they are.

- `projection` maps names to JSON Pointers: `/name`, `/tags/0`, or an empty string for the whole body. What is missing
  becomes `null`. As an extension, `*` stands for every element of a list: `/items/*/name` collects their names. Elements
  without the field are skipped, so two such lists can differ in length.
- `schema` refuses an answer that does not match, with 502 `response_mismatch`. Use it only if a wrong answer is worse than
  none.
- An operation with either of them cannot be streamed.

## From an OpenAPI file

Convert the operations that are needed, not the whole file. A script is worth it from about ten operations on.

| OpenAPI | Loom |
| --- | --- |
| `servers[0].url` | `base_url` of the service, with its path |
| `operationId: getItem` | the name of the operation, in lowercase: `get-item` |
| `parameters` in `path`, `query`, `header` | properties of `request.path`, `.query`, `.headers`; if `required`, also in the `required` list of that part |
| a header with one fixed value, such as a version | nothing: it goes into the `headers` of every key |
| a list with `explode: false` or a comma format | a string, with "comma-separated" in its `description` |
| `requestBody`, `application/json` | `request.body` |
| `requestBody`, `application/x-www-form-urlencoded` | `request.body` and `content_type` |
| `$ref: '#/components/schemas/Item'` | `"$ref": "#/$defs/Item"`, with `Item` and all it refers to copied into the `$defs` of that part |
| `nullable: true` | `"type": ["string", "null"]`; Loom takes `nullable` without complaint, but it has no effect |
| `exclusiveMinimum: true` with `minimum: 0` | `"exclusiveMinimum": 0` |
| `securitySchemes` | `auth` of the service |
| `responses` | nothing, or a `projection` of the fields that clients use |

`nullable` and the boolean `exclusiveMinimum` only occur in OpenAPI 3.0 and before.

## What does not fit

- File uploads (`multipart/form-data`) and other bodies that are neither JSON nor a form need pass-through:
  `/v1/proxy/{service}/{path}`, which mirrors the request and the answer and validates nothing.
- Binary answers arrive as `body_base64` instead of `body`.
- Links in answers, such as `next` for the following page, lead to the API itself, where the client has no key. Take the
  page or cursor out of the link and send it as a parameter.
- WebSockets are not supported.

## Tools for AI agents

An operation with a `tool` is offered over MCP as `service__operation`. The whole name may have up to 64 lowercase letters,
digits, `_` and `-`, starting with a letter. So an operation with a dot in its name cannot be a tool.

- `description` (1 to 1024 characters) is all that a model knows: say what the tool does and when to use it. Describe the
  parameters in the schemas, and the service in its own `description`, which helps to find the right tool among many.
- Publish few tools. Models choose worse the more they see.
- Give each a `projection`. Of a result with more than 48 KiB, an agent only gets the beginning and the advice to ask for
  less. `max_result_bytes` changes that, up to 1 MiB.
- GET and HEAD are announced as read-only and all else as destructive, which agents go by when they decide whether to ask
  a person. Correct it with `read_only` and `destructive` where that is wrong, never to get around the question.
- Properties of `path`, `query`, `headers` and `body` become one flat list of arguments. If a name occurs twice, or a schema
  says more than which properties there are (`oneOf`, for example), the four parts are the arguments instead.

To see what agents see, list the tools, or call one with `"method": "tools/call"` and
`"params": {"name": "acme__get-item", "arguments": {"id": 7}}`:

```bash
set -a; . ./.env; set +a
curl -sS "$LOOM_URL/mcp" -H "Authorization: Bearer $LOOM_TOKEN" -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}' | jq -c '.result.tools[] | {name, inputSchema}'
```

Clients keep the list for a minute. An `Idempotency-Key` must not be one of a client's fixed headers: every later call would
get the answer to the first.
