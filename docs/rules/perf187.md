# PERF187 — `lib.imap0` ignoring the element value {#perf187}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF187` |
| **Slug** | `imap0-unused-value` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF187]` |

## Why it hurts

In Nixpkgs, `lib.imap0 f list` is implemented in pure Nix as `builtins.genList (n: f n (builtins.elemAt list n)) (builtins.length list)`. When the callback ignores the element value (`i: _: body`), `lib.imap0` still wraps `f` in an extra closure, allocates an `Env` frame, and creates an unused `builtins.elemAt list n` thunk for every index $0 \dots n-1$.

- **C++ Nix**: Calling `builtins.genList (i: body) (builtins.length items)` directly removes the outer `lib.imap0` wrapper closure, per-element curried dispatch, and every dead `elemAt` thunk, saving **22%–96% of GC allocations**, **99.7%–99.9% of thunks**, **67%–70% of `Env` frames and Nix calls**, and **60% of lookups**.
- **`iets`**: Keeps $n$ unforced `elemAt` thunks and redundant wrapper closures completely out of bump-allocated worker arenas.

## Before (slow)

```nix
lib.imap0 (i: _: "slot-${toString i}") items
```

## After (fast)

```nix
builtins.genList (i: "slot-${toString i}") (builtins.length items)
```

## When to ignore / Edge cases

- **1-based indexing (`lib.imap1`)**: `lib.imap1` passes `i + 1` instead of `i`; if ignoring the value in `lib.imap1`, write `builtins.genList (i: bodyWith (i + 1)) (builtins.length items)`.
- **Laziness preserved**: Neither `lib.imap0 (i: _: ...)` nor `builtins.genList ... (builtins.length items)` forces the elements of `items` (both only force the list spine to determine its length), so semantics are identical.
- **When `body` actually uses the element**: `PERF187` only triggers when the second parameter is `_` or unreferenced in the body. Suppress with `# nixperf: ignore[PERF187]`.

## See also

[PERF012](#perf012), [PERF040](#perf040), [RT016](#rt016), [RT027](#rt027)
