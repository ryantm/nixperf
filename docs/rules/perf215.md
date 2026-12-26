# PERF215 — `builtins.length` / `builtins.tail` on a literal list allocates the list unnecessarily {#perf215}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF215` (`static-length-and-tail-literal-list`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

Nix lists are contiguous arrays of `Value*` pointers. Calling `builtins.length [ a b c ]` allocates a 3-element array of thunks just to read its compile-time length `3` and discard the array. Calling `builtins.tail [ a b c ]` allocates the 3-element array and then allocates a second 2-element array copying pointers `1..2`. In C++ Nix this creates needless Boehm GC garbage; in `iets`, the discarded source list stays resident in the worker bump arena until evaluation ends.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` across `n ∈ {50, 500, 2000}`: **-44.6% to -94.6% GC allocations** and **-98.0% to -100.0% thunks and lookups**.

## Before (slow)

```nix
{
  count = builtins.length [ a b c ];
  remaining = builtins.tail [ a b c ];
}
```

## After (fast)

```nix
{
  count = 3;
  remaining = [ b c ];
}
```

## When to ignore / Edge cases

- **Laziness preserved**: Neither `builtins.length` nor `builtins.tail` forces any element of the list (the dropped head in `tail` is never evaluated), so replacing them with the integer literal or sliced list literal preserves exact Nix semantics.
- **Empty `builtins.tail [ ]`**: `builtins.tail [ ]` throws an evaluation error; the rule does not rewrite empty-list `tail`.
- **Unit tests**: Suppress with `# nixperf: ignore[PERF215]` in tests validating `builtins.length` or `builtins.tail`.

## See also

[PERF025](#perf025), [PERF211](#perf211), [PERF225](#perf225), [RT027](#rt027)
