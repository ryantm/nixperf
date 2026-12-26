# PERF012: `genList (i: ... elemAt xs i ...) (length xs)` instead of `builtins.map` {#perf012}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF012` |
| **Slug** | `gen-list-elem-at` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF012]` |

## Why it hurts

Iterating over a list by index with `builtins.genList (i: ... builtins.elemAt xs i ...) (builtins.length xs)` when `i` is only used to index `xs` adds avoidable indirection on every element:

- **C++ Nix**: `builtins.map` walks `xs`'s contiguous `Value*` array directly in C++, whereas `genList` + `elemAt` allocates an integer `Value` for every index `0..n-1`, creates closure thunks capturing `xs` and `i`, and dispatches `n` bounds-checked `elemAt` primop calls ([RT027](#rt027)).
- **`iets`**: Generates extra index values and `elemAt` thunk nodes in the worker bump arena instead of mapping directly over the list slice.

Observed across 2 sites in `nixpkgs` (100% sampled precision; both auto-fixes parse cleanly).

## Before (slow)

```nix
# Allocates integer indices and dispatches bounds-checked elemAt per element
builtins.genList (i: transform (builtins.elemAt xs i)) (builtins.length xs)
```

## After (fast)

```nix
# Direct single-pass iteration over the underlying list array
builtins.map (x: transform x) xs
```

## When to ignore / Edge cases

- **Index used elsewhere**: If `i` is used directly (e.g., for numbering `"item-${toString i}"`, slicing, or indexing a second list `builtins.elemAt ys i`), keep `builtins.genList` (or `lib.imap0`).
- **Laziness**: Both `genList` and `map` produce a list of lazy thunks of length `builtins.length xs`; `map` is strictly cleaner and faster when `i` only indexes `xs`. Suppress unusual cases with `# nixperf: ignore[PERF012]`.

## See also

[RT027](#rt027), [PERF025](#perf025), [PERF040](#perf040)
