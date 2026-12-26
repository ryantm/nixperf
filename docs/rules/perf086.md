# PERF086 — `builtins.elem` linearly scans a large static string list (>=12 items) inside a loop {#perf086}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF086` (`elem-large-static-list-in-loop`) |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF086]` |

## Why it hurts

`builtins.elem x list` performs an O(m) linear scan comparing `x` against every element until a match is found. When `list` is a static literal of 12 or more strings evaluated inside `filter`, `any`, `all`, `map`, `concatMap`, or a fold over `n` items, total work becomes O(n * m) string comparisons—and in Nix the list literal inside the lambda body is also re-instantiated per iteration.

Hoisting the static strings once into an attrset `{ "k0" = true; ... }` outside the loop switches membership testing to `set ? ${x}`, which performs an O(log m) binary search over Nix's sorted `Bindings` array (or hash/binary lookup in `iets`) with zero per-iteration list allocations. This eliminates 40%–78% of GC allocations and 27%–35% of thunks on both C++ Nix and `iets`.

## Before (slow)

```nix
builtins.filter (
  x:
  builtins.elem x [
    "c" "cpp" "go" "rust" "zig" "python"
    "ruby" "perl" "java" "kotlin" "swift" "haskell"
  ]
) languages
```

## After (fast)

```nix
let
  allowed = {
    c = true; cpp = true; go = true; rust = true; zig = true; python = true;
    ruby = true; perl = true; java = true; kotlin = true; swift = true; haskell = true;
  };
in
builtins.filter (x: builtins.isString x && (allowed ? ${x})) languages
```

## When to ignore / Edge cases

- **Non-string elements**: `builtins.elem` safely returns `false` when `x` is an int, null, or attrset, whereas `set ? ${x}` throws on non-strings unless guarded by `builtins.isString x && ...` (the auto-fixer always includes this guard).
- **Do NOT inline the attrset inside the lambda**: Placing `{ ... } ? ${x}` inside `(x: ...)` allocates a brand-new attrset on every iteration (see [PERF104](#perf104)); always hoist it to an outer `let`.
- **Small lists**: For fewer than 12 items, linear `builtins.elem` is already fast in C++/Rust and not flagged.
- Suppress with `# nixperf: ignore[PERF086]`.

## See also

[PERF005](#perf005), [PERF009](#perf009), [PERF074](#perf074), [PERF104](#perf104), [RT014](#rt014)
