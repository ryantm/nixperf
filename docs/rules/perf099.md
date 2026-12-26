# PERF099 — `concatStringsSep`/`concatStrings` on a small literal list allocates a list instead of string interpolation {#perf099}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF099` (`concat-strings-sep-empty-literal-list`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF099]` |

## Why it hurts

Calling `builtins.concatStringsSep "" [ "pre-" x "-suf" ]` or `lib.concatStrings [ "pre-" x "-suf" ]` on a fixed 2–8 element literal list allocates a `Value` list array of pointers, populates a thunk for every element, and dispatches through a primop (or pure-Nix `lib.concatStrings` wrapper). By contrast, Nix parses `"pre-${x}-suf"` directly into a single flat `ExprConcatStrings` AST node that streams every piece directly into one output buffer with zero intermediate list allocation.

In C++ Nix and `iets`, replacing small literal lists with direct string interpolation cuts allocations by 24%–26% and eliminates up to 99.9% of per-element list thunks inside hot loops.

## Before (slow)

```nix
builtins.concatStringsSep "" [ "pkg-" name "-" version ]
```

## After (fast)

```nix
"pkg-${name}-${version}"
```

## When to ignore / Edge cases

- **Non-empty separators outside loops**: For readability, `PERF099` only flags non-empty separators (like `concatStringsSep "," [ a b c ]`) inside loops; outside loops only `""` / `lib.concatStrings` is flagged.
- **Type coercion differences**: String interpolation `"${x}"` uses Nix's `coerceToString` (which accepts derivations and path-like attrsets with `__toString`, and copies path literals to `/nix/store`), whereas `builtins.concatStringsSep` also coerces strings/derivations/paths via `coerceToString`—avoid passing bare local path literals if you do not want a store copy (see [PERF080](#perf080)).
- **Long multi-line string lists**: When building a multi-line text block from 8+ lines or complex interpolated fragments, `concatStringsSep "\n" [ ... ]` is clearer and intentionally not flagged. Suppress with `# nixperf: ignore[PERF099]`.

## See also

[PERF042](#perf042), [PERF049](#perf049), [PERF080](#perf080), [PERF105](#perf105), [RT023](#rt023)
