# PERF110 — `stringLength`/`substring`/`unsafeDiscardStringContext` on a path literal silently copies it to `/nix/store` {#perf110}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF110` (`path-literal-in-string-primop`) |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF110]` |

## Why it hurts

Unlike `builtins.toString ./src`—which formats the local filesystem path purely in memory without touching the Nix store—C++ Nix implements `builtins.stringLength`, `builtins.substring`, and `builtins.unsafeDiscardStringContext` by calling `coerceToString(..., copyToStore = true)`. Passing a path literal directly to any of these primops **silently NAR-hashes and copies the entire file or directory tree into `/nix/store`** during evaluation, and then measures or slices the resulting `/nix/store/<hash>-...` string.

On a directory path like `./.` or `./src`, both C++ Nix and `iets` (`store-add` NAR volume, [RT029](#rt029)) pay synchronous disk reads, SHA-256 NAR hashing, store-daemon IPC, and store bloat—invalidating eval caches whenever any file in that tree changes.

## Before (slow)

```nix
let
  rootLen = builtins.stringLength ./.;
in
builtins.substring rootLen 999 (builtins.toString ./src/main.c)
```

## After (fast)

```nix
let
  rootLen = builtins.stringLength (builtins.toString ./.);
in
builtins.substring rootLen 999 (builtins.toString ./src/main.c)
```

## When to ignore / Edge cases

- **Intentional store path**: If you actually *want* the `/nix/store/<hash>-...` path length or string (rare), filter the directory first with `lib.fileset.toSource` or `builtins.path` so `.git` and build artifacts are excluded, and make the intent explicit via `"${filteredSrc}"`.
- **Relative path computation**: Prefer `lib.path.removePrefix ./. ./src/main.c` over manual `stringLength`/`substring` arithmetic on paths.
- Suppress intentional store-copy coercions with `# nixperf: ignore[PERF110]`.

## See also

[PERF016](#perf016), [PERF080](#perf080), [RT024](#rt024), [RT029](#rt029)
