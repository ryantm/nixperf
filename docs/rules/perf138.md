# PERF138: `lib.concatLines (map (x: "...") xs)` runs two `map` passes instead of single-pass `builtins.concatStringsSep ""` {#perf138}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF138` |
| **Slug** | `concat-lines-of-map-string` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | iets-amplified (C++ Nix & iets) |
| **Suppress** | `# nixperf: ignore[PERF138]` |

## Why it hurts

`lib.concatLines` is defined in Nixpkgs as `list: builtins.concatStringsSep "\n" list + "\n"` (or `concatMapStrings (s: s + "\n")` in older/variant helpers — note that `concatLines [ ]` returns `""` while non-empty lists append a trailing `\n`). When paired with `builtins.map (x: "...") xs`, `lib.concatLines` adds a pure-Nix function call and extra string-concatenation pass over the mapped list, allocating intermediate string buffers and thunks before the final join.

Embedding `\n` directly at the end of each mapped string and joining with `builtins.concatStringsSep ""` computes the exact output in one native C++ pass (including returning `""` for `[ ]`). In **C++ Nix**, this cuts **16%–23% of GC allocations** and extra thunks across all input sizes. In **`iets`**, avoiding the extra intermediate string copy/thunk pass reduces permanent bump-arena memory retention.

## Before (slow)

```nix
lib.concatLines (builtins.map (h: "kdc = ${h}:88") servers)
```

## After (fast)

```nix
builtins.concatStringsSep "" (builtins.map (h: "kdc = ${h}:88\n") servers)
```

## When to ignore / Edge cases

- **Empty list semantics**: Both `lib.concatLines [ ]` and `builtins.concatStringsSep "" (builtins.map (h: "...\n") [ ])` evaluate to `""`, and for non-empty lists both produce every line terminated by `\n`.
- **Indented multi-line strings (`''...''`)**: `nixperf` skips indented strings because stripping common indentation makes appending `\n` subtler; only standard `"..."` string literals are auto-fixed.
- **Readability in cold config files**: As an `info` rule, the allocation savings matter most for large lists or frequently evaluated modules. Suppress individual sites with `# nixperf: ignore[PERF138]`.

## See also

[PERF003](#perf003), [PERF049](#perf049), [PERF099](#perf099), [PERF160](#perf160)
