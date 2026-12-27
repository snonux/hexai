# The Hexai guide

## Chapters

| # | Chapter | What you will do |
|---|---------|------------------|
| 1 | [Installing](01-installing.md) | Install the five binaries or build them from source, then set up Helix, tmux, and Taskwarrior |
| 2 | [Your first configuration](02-configuration.md) | Choose local or cloud inference; edit settings and override them per project |
| 3 | [The command line](03-command-line.md) | Ask questions, pipe files, open your editor, cache replies, and simulate streaming |
| 4 | [Models and providers](04-models-and-providers.md) | Choose a model per feature, compare providers, and configure fallback |
| 5 | [Completions in Helix](05-completions-in-helix.md) | Register the LSP server, request completions, and control context and ignored files |
| 6 | [Chat and inline prompts](06-chat-and-inline-prompts.md) | Ask follow-up questions inside a file, replace prompt tags, and reload settings |
| 7 | [Code actions](07-code-actions.md) | Rewrite, document, fix diagnostics, generate Go tests, and use the tmux action menu |
| 8 | [Your own actions and prompts](08-custom-actions-and-prompts.md) | Add reusable actions, replace the menu, and customize prompt templates |
| 9 | [Tmux status](09-tmux-status.md) | Show live requests and usage statistics; set colors and width |
| 10 | [Project tasks with ask](10-project-tasks-with-ask.md) | Scope tasks, manage dependencies and dates, watch progress, and enable Fish completion |
| 11 | [Files and troubleshooting](11-files-and-troubleshooting.md) | Find logs and caches, diagnose failures, and run development checks |
| 12 | [MCP server: experimental setup](12-mcp-server-setup.md) | Install the deprecated server, configure clients, and try an isolated collection |
| 13 | [MCP prompts and authoring](13-mcp-prompts-and-authoring.md) | Use meta-prompts, write templates, manage records, and import/export JSONL |
| 14 | [MCP protocol reference](14-mcp-protocol-reference.md) | Initialize stdio sessions, discover prompts/tools, mutate records, and handle errors |
| 15 | [MCP backups, sharing, and troubleshooting](15-mcp-backups-and-troubleshooting.md) | Restore data, share collections, export commands, and diagnose the experimental server |

**Start here: [1. Installing →](01-installing.md).**

## Following along

A book about using Hexai, from your first command to an editor that completes
code, answers questions, and changes a selection for you. Each chapter explains
the feature, gives you something to try, and shows it running in a terminal.
Read in order to set everything up, or jump to the tool you need.

Examples use a small Go function, `Add`, and a git repository called
`hexai-demo`. The CLI and task chapters work without an editor. Code completion,
chat, and actions need a configured provider. Both `ask` and `nask` need
Taskwarrior but no LLM.
Shell examples use Bash unless a block says `fish`, `toml`, or `tmux`.

The recordings run the **real Hexai binaries**, Helix, tmux, and Taskwarrior.
LLM replies come from a deterministic **local HTTP fixture**, so they demonstrate
the interaction without requiring credentials or making paid API calls. The
`demo-fast` and `demo-careful` names in the animations are fixture names, not
models to install. Real provider replies, timing, versions, and task aliases
will differ. The TPS simulation in chapter 3 is Hexai's own offline mode.

Every chapter includes commands and explanations so you can follow it without
playing the animation. Click a GIF to open it if your viewer pauses animations.

The [commented configuration file](../../config.toml.example) is the complete
option reference. Chapters 1–11 cover the maintained tools. Chapters 12–15
cover the **experimental, deprecated MCP server**, which is not actively
maintained; each MCP chapter retains that warning.

## Appendix: Recording the guide

The [recording sources](recordings/readme.md) include VHS tapes, a local
response fixture, and a runner that uses temporary configuration, cache,
state, and Taskwarrior paths. From the repository root:

```sh
bash scripts/record-guide.sh
# Or render just one chapter:
bash scripts/record-guide.sh 06-chat-inline
```
