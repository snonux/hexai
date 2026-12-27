# 14. MCP protocol reference

> **Experimental and deprecated:** the methods below describe this binary's
> implemented protocol, including Hexai-specific mutation extensions.

## Transport, initialization, and capabilities

The server uses JSON-RPC 2.0 with **one compact JSON message per line** on
stdin/stdout. JSON strings may contain escaped `\n`, but a message cannot
span physical lines. There is no LSP `Content-Length` header and no HTTP
listener to call with curl. Startup notices and diagnostics use stderr or
the selected log, keeping stdout for protocol messages.

Initialize and **wait for its response** before sending other requests.
Handlers run concurrently, so piping several lines without waiting can race
the handshake, and later responses can arrive out of order. Match request
IDs and accept notifications without an ID.

```json
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"my-client","version":"1.0"}}}
```

The supported protocol versions are `2025-11-25`, `2025-06-18`, `2025-03-26`,
and `2024-11-05`. The server echoes a supported requested version; otherwise
it returns its newest supported version, `2025-11-25`. Inspect the negotiated
value in the initialization result:

```json
{
  "jsonrpc": "2.0",
  "id": 1,
  "result": {
    "protocolVersion": "2025-11-25",
    "capabilities": {
      "prompts": {"listChanged": true, "mutable": true},
      "tools": {}
    },
    "serverInfo": {"name": "hexai-mcp-server", "version": "<installed-version>"}
  }
}
```

`mutable` is Hexai's extension capability. `prompts.listChanged` advertises
notifications; the tool list is static, so its false `listChanged` value is
omitted in JSON. The server accepts `notifications/initialized` (and the
legacy `initialized`) after initialization. Resources are not advertised or
implemented by this binary.

## Discover and render prompts

| Method | Parameters | Result |
|--------|------------|--------|
| `prompts/list` | Optional `cursor` | `prompts` metadata and optional `nextCursor` |
| `prompts/get` | `name`, optional string-valued `arguments` map | `description` and rendered `messages` |

Listing returns up to 100 records per page, sorted by name. Pass the returned
`nextCursor` unchanged to fetch the next page, and stop when it is absent or
empty. The listing includes names, titles, descriptions, and argument
metadata; it does not include message bodies or tags. Retrieve a prompt to
render its messages:

```json
{"jsonrpc":"2.0","id":2,"method":"prompts/list","params":{}}
```

```json
{"jsonrpc":"2.0","id":3,"method":"prompts/get","params":{"name":"api_design","arguments":{"resource":"users"}}}
```

After creating the example from chapter 13, the get result contains:

```json
{
  "jsonrpc": "2.0",
  "id": 3,
  "result": {
    "description": "Design endpoints and their request/response formats.",
    "messages": [{"role": "user", "content": {"type": "text", "text": "Design a REST API for users."}}]
  }
}
```

## Discover and call management tools

```json
{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{}}
```

The result contains three tools and their JSON input schemas:

| Tool | Required input | Optional input |
|------|----------------|----------------|
| `create_prompt` | `name`, `title`, nonempty `messages` | `description`, `arguments`, `tags` |
| `update_prompt` | `name` | Nonempty `title`, `description`, `arguments`, `messages`, `tags` |
| `delete_prompt` | `name` | None |

Each argument declaration has a name, description, and required boolean;
each message has a role and a `content` object with `type` and `text`.
`tools/list` has no further pages. A call nests its input under `arguments`:

```json
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"update_prompt","arguments":{"name":"api_design","title":"Design a RESTful API"}}}
```

```json
{"jsonrpc":"2.0","id":5,"result":{"content":[{"type":"text","text":"Successfully updated prompt: api_design"}]}}
```

Successful tool results omit the false `isError` field. A failed operation,
including an unknown tool name, normally returns a result with `isError: true`
and explanatory text. Malformed JSON-RPC parameters can instead produce a
protocol error. Check both forms before reporting success.

## Direct prompt mutation extensions

For clients implementing Hexai's extension methods, the same record fields
are sent directly in `params`:

```json
{
  "jsonrpc": "2.0",
  "id": 6,
  "method": "prompts/create",
  "params": {
    "name": "perf_analysis",
    "title": "Performance Analysis",
    "arguments": [{"name": "code", "required": true}],
    "messages": [{"role": "user", "content": {"type": "text", "text": "Analyze performance: {{code}}"}}],
    "tags": ["performance"]
  }
}
```

```json
{"jsonrpc":"2.0","id":6,"result":{"success":true,"message":"Created prompt: perf_analysis"}}
```

```json
{"jsonrpc":"2.0","id":7,"method":"prompts/update","params":{"name":"perf_analysis","description":"Include profiling suggestions."}}
```

```json
{"jsonrpc":"2.0","id":8,"method":"prompts/delete","params":{"name":"perf_analysis"}}
```

Update/delete results use the same `success` and `message` structure.
Only custom records are mutable. Updates use the nonempty-field behavior
from chapter 13. These three methods extend MCP's standard prompt discovery
and rendering methods; client support for them is not assumed. Prefer the
advertised management tools when your client supports tools.

After a successful create, update, or delete through either interface, the
server sends this notification:

```json
{"jsonrpc":"2.0","method":"notifications/prompts/list_changed"}
```

## Errors and a complete client workflow

A protocol error has an `error` object rather than `result`:

```json
{"jsonrpc":"2.0","id":9,"error":{"code":-32602,"message":"Missing prompt name"}}
```

| Code | Meaning in this implementation |
|------|--------------------------------|
| `-32700` | JSON could not be parsed |
| `-32600` | Invalid request, including use before initialization |
| `-32601` | Unknown method |
| `-32602` | Invalid parameters, unknown prompt on get/update, or missing required arguments |
| `-32603` | Store failure, including some duplicate-name and built-in protection failures on direct mutation methods |

A client workflow is: initialize and check capabilities; send the initialized
notification; list and get prompts; discover management tools; create a
custom record; render it with arguments; update it; then delete it if needed.
Wait for each dependent operation, handle list-change notifications, and check
both protocol errors and tool `isError` results. Re-list to refresh a cached
picker after changes.

For a single-request startup check using a disposable directory:

```sh
mcp_demo_dir=$(mktemp -d -t hexai-mcp-handshake-XXXXXX)
printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}' \
  | hexai-mcp-server --prompts-dir "$mcp_demo_dir" --log "$mcp_demo_dir/server.log"
```

Use the [included stdio client](recordings/mcp-demo.py) for a dependent series
of requests, rather than copying an LSP-framed request from an older example.
The implementation references are [server capabilities](../../internal/mcp/server.go),
[protocol types](../../internal/mcp/types.go),
[prompt handlers](../../internal/mcp/handlers_prompt.go), and
[tool schemas](../../internal/mcp/handlers_tool.go).

---

[← 13. MCP prompts and authoring](13-mcp-prompts-and-authoring.md) · [All chapters](index.md) · [15. MCP backups, sharing, and troubleshooting →](15-mcp-backups-and-troubleshooting.md)
