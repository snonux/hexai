# 12. MCP server: experimental setup

> **DEPRECATION NOTICE: `hexai-mcp-server` is experimental and not actively
> maintained.** Its original prompt-management role has been superseded by
> slash commands and meta-commands in the author's workflow. The code remains
> available for possible future work, with no guarantee of stability or
> continued support. These MCP chapters are retained as a reference.

The Model Context Protocol lets a client discover prompts and tools supplied
by a separate process. Hexai's MCP server stores reusable prompt templates,
renders their arguments, and exposes tools to create, update, and delete
custom prompts. Your MCP client supplies the model that uses those templates;
the server itself does not need an LLM provider or API key.

![The experimental MCP server listing, creating, rendering, updating, and deleting a prompt](images/12-mcp.gif)

This recording uses the real server and a small stdio client, with a temporary
prompt directory. It shows the actual startup warning, successful operations,
a backup file, and a missing-prompt error. Unlike the LLM recordings, this
interaction needs no response fixture.

The request path is:

```mermaid
flowchart TD
    Client["MCP client"] -->|JSON-RPC over stdio| Server["Prompt and tool handlers"]
    Server --> Store["Prompt store"]
    Store --> Builtins["Built-in templates in Go"]
    Store --> Data["user.jsonl and backups/"]
```

## Install the experimental server separately

The normal `mage build` and `mage install` targets install the five maintained
tools from chapter 1. They do **not** install this experimental binary.

```sh
go install git.buetow.org/hexai/cmd/hexai-mcp-server@latest
hexai-mcp-server --version
```

From a checkout, use `go build -o hexai-mcp-server ./cmd/hexai-mcp-server`,
`go install ./cmd/hexai-mcp-server`, or the explicit `mage buildHexaiMCPServer`
build target. The startup deprecation notice is printed to stderr, even for
`--version`; the version itself goes to stdout.

## MCP configuration and file locations

MCP uses the same global/project TOML loading described in chapter 2, with
these additional settings:

```toml
[mcp]
prompts_dir = "~/hexai-prompts"
slashcommand_sync = false
# slashcommand_dir = "~/.claude/commands"
```

| Setting | Flag | Environment override |
|---------|------|----------------------|
| Prompt directory | `--prompts-dir` | `HEXAI_MCP_PROMPTS_DIR` |
| Enable Markdown command export | `--slashcommand-sync` | `HEXAI_MCP_SLASHCOMMAND_SYNC` |
| Export directory | `--slashcommand-dir` | `HEXAI_MCP_SLASHCOMMAND_DIR` |

Nonempty CLI overrides take precedence over environment variables, then
project and global TOML, then defaults. `--slashcommand-sync` enables export;
it does not provide a separate disable override. The current merge only
applies a true sync value: a false value in a later layer cannot undo an
earlier true value. To disable export, remove enabled settings from every
loaded layer and restart. Paths beginning with `~/` are expanded for prompt
storage. An explicit absolute path avoids dependence on the client's working
directory.

The default prompt directory is `~/.local/hexai/data/prompts/`, or
`$XDG_DATA_HOME/prompts/` when XDG_DATA_HOME is set. The server creates this
directory and its `backups/` subdirectory. It creates `user.jsonl` when a
custom prompt is first saved. Built-ins are compiled into the binary;
`default.jsonl` is no longer read or required.

The default log is `~/.local/hexai/state/hexai-mcp-server.log`, or
`$XDG_STATE_HOME/state/hexai-mcp-server.log`. `--log /path/to/file` selects
another log, and `--log ''` sends logs to stderr. `--config /path/to/file`
selects the global-file layer as usual. `--sync-all` exports existing prompts
and exits; see [MCP command export](15-mcp-backups-and-troubleshooting.md#mcp-command-export).

## Connect Claude Code

Register a stdio server with an absolute executable path:

```sh
claude mcp add --transport stdio --scope user hexai-prompts -- \
  "$HOME/go/bin/hexai-mcp-server"
claude mcp list
```

Use `--scope project` to share the registration through the project's
`.mcp.json`. User scope applies across projects and is stored in
`~/.claude.json`. To select a different collection, pass flags after `--`:

```sh
claude mcp add --transport stdio --scope user hexai-go -- \
  "$HOME/go/bin/hexai-mcp-server" \
  --prompts-dir "$HOME/prompts/go" --log /tmp/hexai-go-mcp.log
```

Use `/mcp` inside Claude Code to inspect the connection and tools. Prompt
command names are client-dependent; select a discovered MCP prompt rather
than assuming that an unqualified `/save_prompt` belongs to Hexai. Remove
the registration with `claude mcp remove hexai-prompts --scope user`.
See the [Claude Code MCP reference](https://code.claude.com/docs/en/mcp) for
client-specific scopes and prompt invocation.

## Connect Cursor or another client

Cursor reads global configuration from `~/.cursor/mcp.json` and project
configuration from `.cursor/mcp.json`. Replace the executable path below with
your installed path:

```json
{
  "mcpServers": {
    "hexai-prompts": {
      "type": "stdio",
      "command": "/absolute/path/to/hexai-mcp-server",
      "args": ["--prompts-dir", "/absolute/path/to/hexai-prompts"],
      "env": {}
    }
  }
}
```

Reload the client connection after changing its configuration. Cursor supports
MCP tools and prompts; see its [MCP reference](https://cursor.com/docs/mcp)
for the current configuration UI and supported fields.

Other clients need a local **stdio** server definition with the executable,
arguments, and optional environment. Hexai's server exposes no HTTP endpoint.
Clients that only expose tools can still manage custom prompts with
`create_prompt`, `update_prompt`, and `delete_prompt`; using rendered prompt
templates requires support for MCP prompts.

Register separate instances with separate prompt directories for different
collections, such as general prompts and Go prompts. Avoid simultaneous
writers to the same collection: the store's lock coordinates one process,
not several servers or a manual editor.

## Try a disposable collection

From a checkout, with `hexai-mcp-server` on PATH:

```sh
mcp_demo_dir=$(mktemp -d -t hexai-mcp-guide-XXXXXX)
python3 docs/guide/recordings/mcp-demo.py "$mcp_demo_dir" list
python3 docs/guide/recordings/mcp-demo.py "$mcp_demo_dir" create
python3 docs/guide/recordings/mcp-demo.py "$mcp_demo_dir" get
python3 docs/guide/recordings/mcp-demo.py "$mcp_demo_dir" update
python3 docs/guide/recordings/mcp-demo.py "$mcp_demo_dir" delete
python3 docs/guide/recordings/mcp-demo.py "$mcp_demo_dir" missing
```

The included client initializes the server before each operation and waits
for the matching response ID. It disables command export, stores diagnostics
in the disposable directory, and prints protocol results. The last command
intentionally exits with status 1 to demonstrate an unknown prompt. This
helper is recording/example tooling, not a replacement management CLI.

---

[← 11. Files and troubleshooting](11-files-and-troubleshooting.md) · [All chapters](index.md) · [13. MCP prompts and authoring →](13-mcp-prompts-and-authoring.md)
