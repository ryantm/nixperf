# PERF177 — `concatStringsSep` over `lib.optional` {#perf177}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF177` |
| **Slug** | `concat-strings-sep-of-optional` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF177]` |

## Why it hurts

`lib.optional cond s` always returns either `[ ]` (0 elements) or `[ s ]` (1 element). Passing it directly to `builtins.concatStringsSep sep` allocates a pure-Nix closure call for `lib.optional`, allocates a 0- or 1-element list array, and invokes the `concatStringsSep` C++ primop — even though a separator can never be inserted between fewer than two elements.

- **C++ Nix**: Replacing `builtins.concatStringsSep sep (lib.optional cond s)` with native `if cond then s else ""` removes the curried helper, the singleton list allocation, and the primop call, eliminating **45%–96% of GC allocations**, **99.8%–100% of thunks**, **67%–69% of `Env` frames and Nix calls**, and **99%–100% of lookups**.
- **`iets`**: Avoids allocating throwaway 1-element lists and pure-Nix helper thunks in worker bump arenas.

## Before (slow)

```nix
builtins.concatStringsSep "," (lib.optional enableFeature "--feature")
```

## After (fast)

```nix
if enableFeature then "--feature" else ""
```

## When to ignore / Edge cases

- **String coercion of `s`**: `builtins.concatStringsSep` coerces path/derivation elements to strings (like `"${s}"`), whereas `if cond then s else ""` returns `s` as-is. `PERF177` is safe when `s` is already a string; if `s` is a path or derivation, use `if cond then "${s}" else ""`.
- **Non-constant separator side effects**: If `sep` itself is an expression that could throw on error, `if cond then s else ""` no longer evaluates `sep`.
- **Cold one-shot sites**: When evaluated once outside loops, the savings are small; suppress with `# nixperf: ignore[PERF177]` if needed.

## See also

[PERF068](#perf068), [PERF099](#perf099), [PERF145](#perf145), [PERF201](#perf201), [RT023](#rt023)
