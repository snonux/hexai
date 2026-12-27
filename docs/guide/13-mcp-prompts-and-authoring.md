# 13. MCP prompts and authoring

> **Experimental and deprecated:** this chapter documents the unmaintained
> MCP component. Review templates and changes before using them.

A prompt is a named collection of messages, argument declarations, and
metadata. The server returns the messages to your client; it does not run
them through a model itself. These MCP templates are separate from the
`[prompts.code_action]` settings used by the editor integration.

## Built-in MCP meta-prompts

The binary currently contains four read-only meta-prompts:

| Prompt | Required arguments | Purpose |
|--------|--------------------|---------|
| `save_prompt` | `prompt_name`, `prompt_title` | Turn the current conversation into a reusable template |
| `update_prompt` | `prompt_name` | Retrieve a custom prompt, discuss changes, and preview an update |
| `delete_prompt` | `prompt_name` | Preview removal of a custom prompt and request confirmation |
| `design_prompt` | None | Design a new template from its purpose, arguments, and metadata |

The save/design flows ask about variable parts, description, tags, and message
structure, show the complete proposed prompt, and ask the client model to
wait for approval before saving. The update flow asks the model to retrieve
the existing version and preview changes. The delete flow asks for explicit
confirmation. Those are instructions to the model; the underlying mutation
tools themselves perform a requested operation without an additional
interactive confirmation.

For example, after discussing Go reviews, select the server's `save_prompt`
with `prompt_name="go_best_practices"` and
`prompt_title="Go Best Practices Review"`. Discuss whether `code` is required,
whether `focus_area` should be optional, and tags such as `go` and `review`.
Review the JSON preview before asking the client to save it. To start from
scratch, select `design_prompt`, describe the task, and choose its arguments.

Built-ins cannot be edited, deleted, or shadowed by a custom prompt. Create
a differently named custom copy when you want to adapt one. Old references
to seven built-in coding prompts describe an earlier implementation; the
four meta-prompts above are the current compiled set.

## The complete prompt record

A custom code-review prompt can look like this:

```json
{
  "name": "go_best_practices",
  "title": "Go Best Practices Review",
  "description": "Review Go code for correctness, clarity, and error handling.",
  "arguments": [
    {"name": "code", "description": "Go code to review", "required": true},
    {"name": "focus_area", "description": "Optional review focus", "required": false}
  ],
  "messages": [
    {
      "role": "user",
      "content": {
        "type": "text",
        "text": "Review this Go code:\n\n{{code}}\n\nFocus: {{focus_area}}"
      }
    }
  ],
  "tags": ["go", "review", "quality"],
  "created": "2026-10-15T12:00:00Z",
  "updated": "2026-10-15T12:00:00Z"
}
```

| Field | Meaning |
|-------|---------|
| `name` | Unique identifier; prefer lowercase words joined with underscores |
| `title` | Display name |
| `description` | A short explanation of the task and expected output |
| `arguments` | Named variables, each with a description and a `required` boolean |
| `messages` | Ordered `user` and `assistant` messages with text content |
| `tags` | Categories such as language, domain, task, or difficulty |
| `created`, `updated` | RFC 3339 timestamps supplied by the server for protocol-created records |

Creation requires a nonempty name, title, and at least one message. Use stable
names such as `review_db_schema`, `optimize_sql`, or `security_audit`, helpful
argument names such as `error_message`, and descriptions explaining what
will be produced. Keep tags consistent, for example `go`, `testing`, `web`,
`database`, `review`, or `beginner`.

## Template substitution and conversations

Use `{{code}}` for an argument named `code`. Substitution is literal and
case-sensitive, so `{{Code}}` is a different placeholder. Supply `""` for an
optional argument you want blank; omitted optional placeholders remain
literal. Required arguments must be present, though an empty string counts
as present. There are no template conditionals or automatic default values.
Write fallback guidance into the prompt text and pass a value explicitly.

Use `\n` inside a JSON string for line breaks. A template such as
`"Hello {{name}}! Your age is {{age}}."` becomes
`"Hello Alice! Your age is 30."` with the corresponding string arguments.
Several messages can establish a conversation:

```json
{
  "messages": [
    {"role": "user", "content": {"type": "text", "text": "What is {{topic}}?"}},
    {"role": "assistant", "content": {"type": "text", "text": "Here is an explanation of {{topic}}."}},
    {"role": "user", "content": {"type": "text", "text": "Apply that to this code:\n{{code}}"}}
  ]
}
```

Useful templates to save with the same record structure include:

| Task/name | Arguments | Message template |
|-----------|-----------|------------------|
| SQL optimization / `optimize_sql` | `query` required | `Optimize {{query}}. Discuss indexes, query structure, and performance.` |
| Algorithm optimization / `optimize_algorithm` | `code` required, `constraints` optional | `Optimize {{code}} under {{constraints}}. Give time/space complexity, suggestions, and an implementation.` |
| API design / `design_endpoint` | `resource`, `operations` required | `Design REST endpoints for {{resource}} supporting {{operations}}. Include methods, bodies, status codes, and authentication.` |
| Security review / `security_audit` | `code` required | `Audit {{code}} for vulnerabilities. Explain each issue and a correction.` |
| Database review / `review_db_schema` | `schema` required, `db_type` optional | `Review {{schema}} for {{db_type}}, focusing on performance and correctness.` |

## Create, update, and delete through the client

Ask the client to use `create_prompt` with a record's name, title, arguments,
messages, description, and tags. For example, a `tools/call` request is:

```json
{
  "jsonrpc": "2.0",
  "id": 2,
  "method": "tools/call",
  "params": {
    "name": "create_prompt",
    "arguments": {
      "name": "api_design",
      "title": "Design REST API",
      "description": "Design endpoints and their request/response formats.",
      "arguments": [{"name": "resource", "required": true}],
      "messages": [{"role": "user", "content": {"type": "text", "text": "Design a REST API for {{resource}}."}}],
      "tags": ["api", "rest", "design"]
    }
  }
}
```

`update_prompt` identifies the record by name and accepts the fields to
change. A nonempty arguments/messages/tags array replaces the whole array.
**Empty strings and empty arrays are ignored by updates**, so these calls
cannot clear a description or remove all tags. For that, edit a backed-up
`user.jsonl` while server writers are stopped. `delete_prompt` removes only
a custom record. [The protocol chapter](14-mcp-protocol-reference.md) also
shows the direct `prompts/create`, `prompts/update`, and `prompts/delete`
extensions for clients that implement them.

Writes through either interface take effect on the next list/get request.
The server sends a list-change notification after successful protocol
mutations; a client may still need to refresh its cached prompt picker.

## Edit, import, export, and count JSONL records

`user.jsonl` contains one **complete JSON object per physical line**. The
pretty-printed record above explains the fields; compact it before appending.
For these commands, set the actual collection directory first:

```sh
prompts_dir="$HOME/hexai-prompts"
mkdir -p "$prompts_dir"
jq -c . my-prompt.json >> "$prompts_dir/user.jsonl"
jq -c 'select(.name == "api_design")' "$prompts_dir/user.jsonl" > api-design.json
jq -s length "$prompts_dir/user.jsonl"
jq -s . "$prompts_dir/user.jsonl" > /dev/null
```

The first command imports a record from a normal JSON file; the next exports
one record by name. Check for name conflicts before importing. `jq -s length`
counts records, and `jq -s .` checks JSON syntax. Direct writes bypass backup
creation, timestamps, and change notifications. Stop other writers and make
a copy first; a running server reads the file again for later list/get calls.

Invalid JSON lines produce warnings and are skipped. Duplicate custom names
are not a supported collection format. A user record with a built-in name is
skipped in favor of the compiled template. Keep your source JSON files in git
when you want reviewable imports and exports.

## Write records with Python

This example expands the path, supplies timezone-aware timestamps, and
appends compact JSONL. Choose an unused name before running it, and stop
other writers first. It bypasses the server's automatic backups.

```python
import json
from datetime import datetime, timezone
from pathlib import Path

path = Path("~/hexai-prompts/user.jsonl").expanduser()
path.parent.mkdir(parents=True, exist_ok=True)
now = datetime.now(timezone.utc).isoformat()
prompt = {
    "name": "security_audit",
    "title": "Security Audit",
    "description": "Review code for security vulnerabilities.",
    "arguments": [{"name": "code", "description": "Code to audit", "required": True}],
    "messages": [{"role": "user", "content": {
        "type": "text", "text": "Audit this code:\n\n{{code}}"}}],
    "tags": ["security", "audit"],
    "created": now,
    "updated": now,
}
with path.open("a") as stream:
    stream.write(json.dumps(prompt) + "\n")
```

## Work with the store from Go

Within this repository, `internal/promptstore` exposes `NewJSONLStore`,
`Prompt`, `PromptArgument`, `PromptMessage`, and `MessageContent`. The store
interface provides `List(cursor, limit)`, `Get(name)`, `Create`, `Update`,
`Delete`, and `SearchByTags`. Tag search uses AND matching. The concrete
`JSONLStore` also provides `ListBackups` and `RestoreBackup`.

For a Go tool inside the Hexai module, an abbreviated creation example is:

```go
store, err := promptstore.NewJSONLStore(absolutePromptsDir)
if err != nil {
    return err
}
return store.Create(&promptstore.Prompt{
    Name: "review_code",
    Title: "Review Code",
    Arguments: []promptstore.PromptArgument{{Name: "code", Required: true}},
    Messages: []promptstore.PromptMessage{{
        Role: "user",
        Content: promptstore.MessageContent{Type: "text", Text: "Review {{code}}"},
    }},
})
```

This uses `git.buetow.org/hexai/internal/promptstore`, so Go's `internal`
package rules prevent importing it from an unrelated external module.
`NewJSONLStore` expects the resolved directory; expand `~` yourself. See
[store types](../../internal/promptstore/types.go) and
[store operations](../../internal/promptstore/store.go) for the full signatures.

---

[← 12. MCP server: experimental setup](12-mcp-server-setup.md) · [All chapters](index.md) · [14. MCP protocol reference →](14-mcp-protocol-reference.md)
