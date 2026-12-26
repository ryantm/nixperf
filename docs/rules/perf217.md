# PERF217 — `?` or `builtins.hasAttr` on a plain static attrset literal allocates a throwaway attrset {#perf217}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF217` (`static-has-attr-literal-set`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

Evaluating `{ a = 1; b = x; } ? a` or `builtins.hasAttr "a" { a = 1; b = x; }` allocates a complete `Bindings` attrset, sorts its keys, and runs a binary search—all to return a boolean that is statically known from the literal keys. In C++ Nix, this allocates a short-lived `Bindings` object and attribute thunks on the Boehm GC heap; in `iets`, the throwaway attrset remains in the bump-allocated arena until exit.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` across `n ∈ {50, 500, 2000}`: **-73.4% to -90.4% GC allocations**.

## Before (slow)

```nix
{
  hasA = { a = 1; b = x; } ? a;
  hasC = builtins.hasAttr "c" { a = 1; b = x; };
}
```

## After (fast)

```nix
{
  hasA = true;
  hasC = false;
}
```

## When to ignore / Edge cases

- **Laziness preserved**: Both `?` and `builtins.hasAttr` check only attribute existence without forcing any attribute values (even `b = throw "boom"`), so folding to `true` or `false` preserves exact Nix semantics.
- **Dynamic attribute names (`${k} = v`) or `rec` sets**: Not rewritten when key presence cannot be determined statically.
- **Unit tests**: Suppress with `# nixperf: ignore[PERF217]` in tests exercising `?` or `builtins.hasAttr`.

## See also

[PERF009](#perf009), [PERF209](#perf209), [PERF216](#perf216), [RT014](#rt014)
