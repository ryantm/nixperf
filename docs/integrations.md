# Configuration, CI & Editor Integrations {#integrations}

`nixperf` is designed to drop directly into existing Nix repositories, CI pipelines, and editors with zero external runtime dependencies.

---

## Project Configuration (`nixperf.toml`)

`nixperf lint` automatically discovers `nixperf.toml` or `.nixperf.toml` by walking up from the target path to the git repository root. Use `-config <path>` to specify an explicit file or `-no-config` to ignore repository configuration.

**Precedence:** built-in defaults `<` `nixperf.toml` `<` explicit CLI flags.

```toml
# nixperf.toml
preset = "recommended"       # strict | recommended | minimal | iets | nixos
min_severity = "info"        # error | warning | info
fail_on = "warning"          # error | warning | info | none
color = "auto"               # auto | always | never (for -format rich)

# Additional rules to enable or disable (by ID or slug)
enable = ["PERF018"]
disable = ["PERF022"]

# Directories or globs to skip
exclude = ["vendor/**", "generated/*.nix"]

# Per-path rule overrides (evaluated in order)
[[overrides]]
paths = ["tests/**", "testdata/**"]
disable = ["*"]
enable = ["PERF001", "PERF002", "PERF017"]

[[overrides]]
paths = ["modules/**"]
min_severity = "warning"
```

---

## Curated Lint Presets (`-preset`)

Adopt `nixperf` incrementally using curated presets before turning on the full 242-rule audit:

| Preset | Focus |
| --- | --- |
| `strict` | All 242 rules enabled (default when no preset is set). |
| `recommended` | All `error` and `warning` rules plus high-ROI deterministic auto-fixers; silences low-signal `info` micro-nits. |
| `minimal` | Near-0% false-positive core (~26 rules): all `error` rules plus critical $O(N^2)$, IFD, unfiltered `./.`, and duplicate `nixpkgs` flake inputs (`PERF078`). |
| `iets` | Tuned for the `iets` bump-arena evaluator: disables C++ Boehm-GC-only (`PERF235`) and legacy-Nix-only (`PERF111`) rules, and tags `iets-amplified` findings with `[iets-amplified]`. |
| `nixos` | Focused on NixOS module system (`evalModules`), flake/import/data graphs, store I/O, and lazy-spine leaks. |

```sh
nixperf lint -preset recommended -format rich .
nixperf lint -preset minimal -fail-on error .
nixperf lint -preset iets .
```

---

## Git Diff Ratcheting (`-diff-only`, `-new-from-rev`)

Introduce `nixperf` into large legacy Nix repositories without fixing historical tech debt first by linting only lines modified in the current working tree or pull request:

```sh
# Lint only working-tree changes + newly added untracked .nix files
nixperf lint -diff-only -format rich .

# Lint only lines changed since origin/main (CI pull-request ratcheting)
nixperf lint -new-from-rev origin/main -preset recommended -format github .
```

---

## Profile-Guided Linting (`-profile`) & Rich Diagnostics (`-format rich`)

Combine runtime flamegraph heat with static analysis so findings on hot lines ($\ge 2.0\%$ sample share) are automatically promoted to `error` with `[HOT X.X%]` tags, while `info` findings in 0%-heat files are suppressed (`-suppress-cold-info=true` by default):

```sh
# 1. Capture a profile JSON snapshot
nixperf profile -json-out profile.json .#packages.x86_64-linux.default

# 2. Run profile-guided lint with rustc/clippy-style source snippets & carets
nixperf lint -profile profile.json -format rich -color auto .
```

---

## GitHub Action (`uses: ryantm/nixperf@main`)

The repository ships a composite GitHub Action ([`action.yml`](https://github.com/ryantm/nixperf/blob/main/action.yml)) supporting three modes: `lint`, `compare`, and `complexity`.

### Pull-Request Lint Ratcheting + SARIF + Sticky PR Comment

```yaml
name: nixperf
on: [pull_request]

permissions:
  contents: read
  pull-requests: write
  security-events: write

jobs:
  lint:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0

      - uses: ryantm/nixperf@main
        with:
          mode: lint
          preset: recommended
          diff-only: "true"
          fail-on: warning
          sarif-file: nixperf.sarif
          comment-pr: "true"

      - uses: github/codeql-action/upload-sarif@v3
        if: always()
        with:
          sarif_file: nixperf.sarif
```

### Evaluation Regression Gate (`mode: compare`) & Complexity Gate (`mode: complexity`)

```yaml
- uses: ryantm/nixperf@main
  with:
    mode: compare
    baseline-json: before.json
    candidate-json: after.json
    max-time-regression: "10"
    max-rss-regression: "15"
    comment-pr: "true"

- uses: ryantm/nixperf@main
  with:
    mode: complexity
    complexity-file: ./lib/lists.nix
    complexity-hunt: "true"
    complexity-fail-superlinear: "true"
```

---

## Editor & AI Agent Setups (`editors/`)

Ready-to-paste configs for `nixperf lsp` (LSP 3.17 diagnostics, Nix/`iets` cost hover, quickfix & E-Graph code actions) and `nixperf mcp` (8 JSON-RPC 2.0 performance tools) live in [`editors/`](https://github.com/ryantm/nixperf/tree/main/editors):

| Editor / Agent | Protocol | Config File | Destination |
| --- | --- | --- | --- |
| **Neovim** (0.11+ & `nvim-lspconfig`) | LSP | `editors/neovim-lsp.lua` | `~/.config/nvim/lua/plugins/nixperf.lua` |
| **Helix** | LSP | `editors/helix-languages.toml` | `~/.config/helix/languages.toml` |
| **Zed** | LSP + MCP | `editors/zed-settings.json` | `~/.config/zed/settings.json` |
| **VS Code** | MCP | `editors/vscode-mcp.json`, `editors/vscode-settings.json` | `.vscode/mcp.json` or User `settings.json` |
| **Claude Code / Desktop** | MCP | `editors/claude-code-mcp.json` | `.mcp.json` or `~/.claude.json` |
| **Cursor / Windsurf / Cline** | MCP | `editors/agent-mcp.json` | Client MCP config |

Pass `["lsp", "-target", "iets"]` or `["lsp", "-target", "both"]` to tune hover cost models and E-Graph refactors for Rust `iets`.

---

## `pre-commit`, `git-hooks.nix`, `treefmt-nix` & Nixpkgs Packaging (`packaging/`)

Ready-to-use packaging and hook definitions live in [`packaging/`](https://github.com/ryantm/nixperf/tree/main/packaging):

- **`pre-commit` / `git-hooks.nix`** (`packaging/pre-commit-hooks.yaml`): provides `nixperf-lint` (`nixperf lint -fail-on warning`) and `nixperf-lint-fix` (`nixperf lint -fix -fail-on warning`).
- **`treefmt-nix`** (`packaging/treefmt-nix.nix`): runs `nixperf lint -fix -fail-on none` at `priority = -1` right before `nixfmt` formats the resulting Nix code.
- **Nixpkgs package** (`packaging/nixpkgs/package.nix`): ready-to-submit `buildGoModule` derivation (`vendorHash = null`, `versionCheckHook`, `nix-update-script`).
