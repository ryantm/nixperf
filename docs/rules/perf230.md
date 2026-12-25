# PERF230: Same local data file or directory read/parsed across multiple files in repository {#perf230}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF230` |
| **Slug** | `cross-file-repeated-data-read` |
| **Severity** | `info` |
| **Category** | `io` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF230]` |

## Overview

Multiple `.nix` files in the same repository independently call `builtins.readFile`, `builtins.readDir`, `lib.importJSON`, `lib.importTOML`, or `builtins.fromJSON (builtins.readFile ...)` on the exact same local path.

## Why this is slow

Nix caches evaluated `.nix` files imported via `import ./helper.nix`, but does **not** cache `builtins.fromJSON`, `builtins.fromTOML`, or `builtins.readDir` across separate files. Every module that reads and parses the shared file pays full I/O, parsing, and heap allocation cost independently.

## Bad

```nix
# module-a.nix
let meta = builtins.fromJSON (builtins.readFile ./versions.json); in ...
# module-b.nix
let meta = builtins.fromJSON (builtins.readFile ./versions.json); in ...
```

## Good

```nix
# versions.nix (evaluated once and memoized by `import`)
builtins.fromJSON (builtins.readFile ./versions.json)
```

## How to fix

Wrap the read/parse in a shared `.nix` file (so `import` memoizes the parsed value) or pass the parsed data via `_module.args` / `specialArgs`.

## Related

[PERF065](#perf065), [PERF079](#perf079), [PERF229](#perf229)
