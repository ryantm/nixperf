# PERF242 — NixOS module forces eager filesystem/JSON/TOML I/O unconditionally inside top-level `imports` {#perf242}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF242` (`nixos-module-eager-top-level-io`) |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | No (advisory) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

During `lib.evalModules`, the NixOS module system must discover the entire module graph *before* evaluating `options` or `config`. That means every module's top-level `imports` list is forced **unconditionally** on every NixOS evaluation—even when `config = lib.mkIf cfg.enable { ... }` is disabled (`false`). If a module's top-level `let` performs `builtins.readDir`, `lib.filesystem.listFilesRecursive`, `lib.importJSON`, `lib.importTOML`, or `builtins.fromJSON (builtins.readFile ...)` and feeds that binding into `imports`, every host evaluation pays the full directory traversal, parsing, and store/heap cost unconditionally.

- **C++ Nix**: Forces synchronous directory reads, JSON/TOML parsing, and dynamic path imports on every `nixos-rebuild` / `nix eval` across all hosts in a flake.
- **`iets`**: Eagerly imports and compiles every discovered `.nix` file into IR (risking [RT030](#rt030)) and allocates parsed data in the bump arena even for disabled services.

## Before (slow)

```nix
{ config, lib, ... }:
let
  # Eagerly scans ./submodules on EVERY NixOS evaluation, even when disabled!
  files = builtins.readDir ./submodules;
in
{
  imports = builtins.map (f: ./submodules + "/${f}") (builtins.attrNames files);
  options.myService.enable = lib.mkEnableOption "myService";
  config = lib.mkIf config.myService.enable { };
}
```

## After (fast)

```nix
{ config, lib, ... }:
{
  # Explicit static imports avoid directory scanning during module discovery
  imports = [
    ./submodules/a.nix
    ./submodules/b.nix
  ];
  options.myService.enable = lib.mkEnableOption "myService";
  config = lib.mkIf config.myService.enable { };
}
```

## When to ignore / Edge cases

- **Intentional auto-loader modules**: Small personal dotfiles repos sometimes use a single top-level `auto-import.nix` over a flat 5-file directory for convenience. If the directory is tiny, never contains build outputs, and you explicitly accept the `readDir` cost, suppress with `# nixperf: ignore[PERF242]`.
- **Conditional data loading**: Remember that `imports` in NixOS can *never* depend on `config` (infinite recursion). Move data-driven configuration (`importJSON`, `readDir` of non-module assets) inside `config = lib.mkIf cfg.enable { ... }` so it remains lazy when disabled.

## See also

[PERF016](#perf016), [PERF070](#perf070), [PERF230](#perf230), [RT006](#rt006), [RT026](#rt026), [RT030](#rt030)
