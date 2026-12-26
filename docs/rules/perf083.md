# PERF083 — Dynamic `imports` using `readDir` / `listFilesRecursive` forces eager traversal of all module files {#perf083}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF083` (`module-dynamic-imports`) |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF083]` |

## Why it hurts

The NixOS and Home Manager module system (`lib.evalModules`) resolves every module's `imports` list eagerly during module-graph discovery, before any `mkIf` option guards take effect. Computing `imports` via `builtins.readDir`, `lib.filesystem.listFilesRecursive`, or `lib.filesystem.packagesFromDirectoryRecursive` forces synchronous filesystem `stat`/`readdir` syscalls across the entire directory tree, then parses, builds ASTs, and merges option declarations for every discovered `.nix` file—even when those modules are disabled.

In C++ Nix, this adds non-GC'd AST/symbol memory (`mem.exprs`, `SymbolTable`), extra `evalModules` option-merge thunks, and defeats evaluation caching whenever any unrelated file in the scanned directory is added or renamed. In `iets`, every eagerly discovered module also pays IR compilation overhead and permanently allocates its parsed/merged thunks into bump-allocated worker arenas.

## Before (slow)

```nix
{ lib, ... }:
{
  imports = lib.filesystem.listFilesRecursive ./modules;
}
```

## After (fast)

```nix
{ ... }:
{
  imports = [
    ./modules/networking.nix
    ./modules/services.nix
  ];
}
```

## When to ignore / Edge cases

- **Auto-discovery registries**: Small, dedicated directories where every `.nix` file is intentionally unconditional (such as a `nixos/modules/module-list.nix`-style plugin drop-in directory with only a few files) may prefer convenience over explicit listing.
- **Scoping matters**: If dynamic discovery is required, restrict it to a narrow leaf directory (never `./.`) and filter out non-`.nix` files before importing.
- Suppress intentionally dynamic module loaders with `# nixperf: ignore[PERF083]`.

## See also

[PERF020](#perf020), [PERF044](#perf044), [PERF070](#perf070), [PERF242](#perf242), [RT006](#rt006), [RT026](#rt026)
