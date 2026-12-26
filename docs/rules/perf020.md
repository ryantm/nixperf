# PERF020: `builtins.readDir` called on repository or parent root (`./.` or `../.`) {#perf020}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF020` |
| **Slug** | `root-read-dir` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | No (manual refactor) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF020]` |

## Why it hurts

Calling `builtins.readDir ./.` or `builtins.readDir ../.` scans every entry at the directory root during evaluation — including unrelated files, build outputs (`result`), `.git`, lockfiles, and editor artifacts:

- **C++ Nix**: Issues `readdir`/`stat` syscalls across all top-level entries, interns unnecessary symbols and attrset bindings, and invalidates flake/evaluator caches whenever any top-level file is added or removed ([RT006](#rt006)).
- **`iets`**: Same filesystem I/O stall plus permanent bump-arena allocations for every irrelevant top-level directory entry string and binding.

Observed across 3 sites in `nixpkgs` (100% sampled precision).

## Before (slow)

```nix
# Enumerates every file at the root and busts eval cache on unrelated additions
builtins.readDir ./.
```

## After (fast)

```nix
# Scope directory discovery to a dedicated subdirectory
builtins.readDir ./modules
```

## When to ignore / Edge cases

- **Subdirectory `default.nix` files**: When `./.` appears inside a dedicated subdirectory such as `pkgs/my-suite/default.nix`, `./.` refers to that subdirectory rather than the repository root. If that subdirectory holds only the files meant to be discovered, the overhead is small — suppress with `# nixperf: ignore[PERF020]`.
- **Static module lists**: Prefer explicit import lists `[ ./a.nix ./b.nix ]` over `readDir` when the set of modules is small and stable, avoiding evaluation-time directory scanning altogether.

## See also

[RT006](#rt006), [PERF016](#perf016), [PERF021](#perf021), [PERF044](#perf044), [PERF242](#perf242)
