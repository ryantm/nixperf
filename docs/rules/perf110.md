# PERF110: `stringLength`/`substring`/`unsafeDiscardStringContext` on a path literal silently copies it to `/nix/store` {#perf110}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF110` |
| **Slug** | `path-literal-in-string-primop` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF110]` |

## Overview

In C++ Nix (`src/libexpr/primops.cc` and `primops/context.cc`), `builtins.stringLength`, `builtins.substring`, and `builtins.unsafeDiscardStringContext` coerce their argument via `coerceToString(..., copyToStore = true)` — unlike `builtins.toString`, `builtins.baseNameOf`, and `builtins.dirOf`, which pass `copyToStore = false`.

## Why this is slow

Passing a path literal like `./.`, `./src`, or `../dir` directly to `builtins.stringLength`, `builtins.substring`, or `builtins.unsafeDiscardStringContext` silently NAR-hashes and copies the entire directory tree into `/nix/store` during evaluation (and invalidates evaluation caching whenever any file in that directory changes).

## Bad

```nix
builtins.stringLength ./src
builtins.unsafeDiscardStringContext ./.
```

## Good

```nix
builtins.stringLength (builtins.toString ./src)
builtins.toString ./.
```

## How to fix

If you only need the local path string (without copying to `/nix/store`), convert with `builtins.toString` first. If you genuinely want a store path, filter it explicitly with `lib.fileset.toSource` or `lib.cleanSource`.

## Related

[PERF016](#perf016), [PERF080](#perf080)
