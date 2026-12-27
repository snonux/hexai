# 15. MCP backups, sharing, and troubleshooting

> **Experimental and deprecated:** backups are useful recovery files, not a
> guarantee against data loss. Keep independent copies of important prompts.

## Automatic MCP backups

Writes through the prompt store create a complete copy of the current
`user.jsonl` before changing it. Both management tools and direct mutation
methods use that store. The first create has nothing to back up if the file
does not exist yet; list/get calls do not create backups. Direct editor or
shell writes bypass this mechanism.

```text
prompts/
├── user.jsonl
└── backups/
    ├── user.jsonl.20261015-120000.123456789
    └── user.jsonl.20261015-120000.123456790
```

Backup filenames use `user.jsonl.YYYYMMDD-HHMMSS.nnnnnnnnn`. The nine
fractional digits record nanoseconds. If the name already exists, the store
advances the timestamp by one nanosecond until it finds an unused name.
Avoid running multiple writers against the same collection. The store
replaces `user.jsonl` atomically but does not coordinate server processes.

After each automatic backup, the store keeps the ten newest backup names
and removes older ones. `NewJSONLStore` sets this limit. There is no TOML
or CLI retention setting. A backup failure blocks the change, while a
cleanup failure only logs a warning.

## Inspect and restore a collection

Set `prompts_dir` to the collection you configured, then list backups:

```sh
prompts_dir="$HOME/hexai-prompts"
ls -lht "$prompts_dir/backups/"
```

Before restoring, stop server writers, preserve the current file, and select
a known backup from that listing. For example, after replacing the timestamp
with the one you chose:

```sh
cp "$prompts_dir/user.jsonl" "$prompts_dir/user.before-restore.jsonl"
cp "$prompts_dir/backups/user.jsonl.20261015-120000.123456789" "$prompts_dir/user.jsonl"
jq -s . "$prompts_dir/user.jsonl" > /dev/null
```

Copy only the relevant existing file if there is no current `user.jsonl`.
Reconnect or refresh the client picker after restoring. The next server
read uses the restored file; a direct file copy sends no change notification.
Restoration itself is not exposed as an MCP tool or protocol method.

Repository Go tooling can type-assert the store to `*promptstore.JSONLStore`
to call `ListBackups()` (newest names first) or `RestoreBackup(name)`. The
latter attempts a `.pre-restore` safety copy before overwriting the user file;
keep your own verified copy as well.

## Share collections with a team

Use a separate git repository for `user.jsonl` or exported individual JSON
records. Point each server at the clone using `--prompts-dir`,
`HEXAI_MCP_PROMPTS_DIR`, or `[mcp] prompts_dir`. For an existing team repository:

```sh
git clone https://github.com/your-team/hexai-prompts "$HOME/hexai-prompts"
export HEXAI_MCP_PROMPTS_DIR="$HOME/hexai-prompts"
```

Review and commit `user.jsonl` after changes, push it, and have other users
pull into their own clones. Stop local writers during a pull or merge and
validate JSONL afterwards. File edits become visible on subsequent reads,
but clients may cache their prompt lists. Backup files and logs can stay
outside version control; decide separately how to retain them.

For a single prompt, use the `jq` import/export commands in chapter 13.
Earlier docs mentioned `hexai-prompt list/add/update/delete/export/backups/restore`;
that CLI is not present in this checkout. Use MCP tools, direct JSONL handling,
or repository Go tooling for those workflows.

## MCP command export

The optional slash-command sync writes Markdown files such as
`hexai-api_design.md` into your chosen commands directory:

```toml
[mcp]
prompts_dir = "~/hexai-prompts"
slashcommand_sync = true
slashcommand_dir = "~/.claude/commands"
```

A create or update through the server exports the title, description,
argument usage, **first user message** as the template, and tags. A delete
removes the corresponding file. Filenames use the `hexai-` prefix and a
sanitized lowercase prompt name. Exported Markdown is an additional client
integration; it does not replace the original multi-message JSONL record.

To export existing prompts once and exit:

```sh
hexai-mcp-server --prompts-dir "$HOME/hexai-prompts" \
  --slashcommand-dir "$HOME/.claude/commands" --sync-all
```

`--sync-all` requires a commands directory and enables sync for that run.
It exports all prompts, including built-ins, one page at a time.
Even with sync enabled, normal startup does not automatically
backfill existing records. Sync failures during a mutation are logged while
the saved prompt remains available through MCP; check both the data and the
export log when an update appears in one place but not the other. Hand-edited
JSONL and restores need another backfill if you also want updated Markdown.

## Troubleshoot the experimental server

| Symptom | Check |
|---------|-------|
| Binary not found | Install the separate binary; use its absolute path in client config and check PATH |
| Permission denied | Confirm the installed file is executable and the prompt/log directories are writable |
| Server does not connect | Use stdio, check client arguments and the MCP log, and keep stdout free of wrapper banners |
| No built-in prompts | Check `prompts/list`; built-ins come from code, so creating `default.jsonl` will not fix discovery |
| Custom prompt missing | Check the effective prompt directory, JSONL syntax, duplicate/built-in name conflicts, and client cache |
| Placeholder remains literal | Match argument names exactly and provide values for optional arguments too |
| Required argument error | Supply every declared required argument in `prompts/get` |
| Update does not clear a field | Empty values are ignored; use a backed-up manual edit with other writers stopped |
| API mutation succeeds but picker is stale | Handle `notifications/prompts/list_changed` or refresh/reconnect the client |
| Export missing or stale | Enable sync, configure a writable command directory, inspect sync warnings, and backfill existing records |
| Missing backup | Check whether a previous file existed, whether someone edited it directly, and whether the backup aged out of the ten most recent copies |

Default diagnostics are in
`~/.local/hexai/state/hexai-mcp-server.log`; an explicit `--log` makes them
easier to find when a client supplies a different environment. Invalid TOML
or an unreadable config can cause the loader to keep defaults; inspect the
log to confirm which collection was selected. Inspect logs and exported
prompts before sharing them because they can contain template content.

For development, the MCP implementation spans `cmd/hexai-mcp-server`,
`internal/hexaimcp`, `internal/mcp`, `internal/promptstore`, and
`internal/slashcommands`. From a checkout:

```sh
go build ./cmd/hexai-mcp-server
go test ./cmd/hexai-mcp-server ./internal/hexaimcp ./internal/mcp ./internal/promptstore ./internal/slashcommands
```

These tests cover protocol discovery and mutations, built-in protection,
template arguments, store writes, backups/restoration, and command export.
Use `mage coverage` for current project coverage rather than the historical
percentages or binary-size claims in the former MCP pages. The optional
[client integration runbook](../../prompts/mcp-server-integration-tests.md)
describes additional checks against a real Claude Code session.

---

[← 14. MCP protocol reference](14-mcp-protocol-reference.md) · [All chapters](index.md)
