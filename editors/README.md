# Editor & AI Agent Integrations for `nixperf`

Ready-to-paste configurations for `nixperf lsp` (LSP 3.17 diagnostics, hover, quickfix & E-Graph code actions) and `nixperf mcp` (Model Context Protocol JSON-RPC 2.0 server).

**Prerequisite:** Ensure `nixperf` is installed and available on your `PATH` (e.g., via `nix profile install github:ryantm/nixperf` or your project's devShell).

| Editor / Client | Protocol | Config File | Destination |
| --- | --- | --- | --- |
| **Neovim** (0.11+ & `nvim-lspconfig`) | LSP | [`neovim-lsp.lua`](./neovim-lsp.lua) | `~/.config/nvim/lua/plugins/nixperf.lua` (or `init.lua`) |
| **Helix** | LSP | [`helix-languages.toml`](./helix-languages.toml) | `~/.config/helix/languages.toml` |
| **Zed** | LSP + MCP | [`zed-settings.json`](./zed-settings.json) | `~/.config/zed/settings.json` |
| **VS Code** (User Settings) | MCP | [`vscode-settings.json`](./vscode-settings.json) | VS Code `settings.json` |
| **VS Code** (Workspace MCP) | MCP | [`vscode-mcp.json`](./vscode-mcp.json) | `.vscode/mcp.json` |
| **Claude Code / Claude Desktop** | MCP | [`claude-code-mcp.json`](./claude-code-mcp.json) | `.mcp.json` or `~/.claude.json` |
| **Generic MCP Agents** (Cursor, Windsurf, Cline, etc.) | MCP | [`agent-mcp.json`](./agent-mcp.json) | Client MCP config file |

## Evaluator Cost Model Target (LSP)

By default `nixperf lsp` uses the Nix evaluator cost model (`-target nix`). To target `iets` or both evaluators in hover and E-Graph code actions, change the LSP args to:

```text
["lsp", "-target", "iets"]
```

or:

```text
["lsp", "-target", "both"]
```
