# PERF178 — `lib.findFirst` testing equality against a string literal {#perf178}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF178` |
| **Slug** | `find-first-eq-literal-over-elem` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF178]` |

## Why it hurts

In Nixpkgs, `lib.findFirst pred default list` is implemented in pure Nix via `lib.foldr` (or recursive thunk chains), dispatching a curried Nix closure and allocating an `Env` frame for every element inspected. When the predicate simply tests equality against a constant string literal (`x: x == "target"`), the matching element's value is already known to be `"target"` — so scanning in pure Nix is completely wasted work compared to the native C++ `builtins.elem` tight loop.

- **C++ Nix**: `builtins.elem` loops over the C++ `Value*` array natively without allocating any Nix closures, `Env` frames, or `foldr` thunks, cutting **up to 100% of GC allocations**, **99.8% of thunks**, **100% of `Env` frames and Nix calls**, and **98%–100% of lookups**.
- **`iets`**: Replaces an $O(n)$ pure-Nix `foldr` thunk chain in worker bump arenas with a single native `builtins.elem` primop call.

## Before (slow)

```nix
lib.findFirst (x: x == "x86_64-linux") null supportedSystems
```

## After (fast)

```nix
if builtins.elem "x86_64-linux" supportedSystems then "x86_64-linux" else null
```

## When to ignore / Edge cases

- **String context preservation**: In Nix, two strings with identical text compare equal under `==` even if one carries a store-path context (`builtins.getContext`). If an element in `xs` has the same string content as `"lit"` *plus* derivation string context that the caller must preserve, `lib.findFirst` returns the original context-bearing element whereas `if builtins.elem "lit" xs then "lit" else def` returns the context-free literal `"lit"`. Suppress with `# nixperf: ignore[PERF178]` in that rare case.
- **Repeated lookups in a loop**: If you check membership repeatedly inside another loop, convert `xs` to an attrset once (`lib.genAttrs xs (_: true)`) for $O(\log n)$ `?` lookups instead of $O(n)$ `builtins.elem` ([PERF005](#perf005)).

## See also

[PERF005](#perf005), [PERF036](#perf036), [PERF134](#perf134), [PERF147](#perf147), [RT014](#rt014), [RT016](#rt016)
