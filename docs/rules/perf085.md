# PERF085 — `lib.recursiveUpdate` with a shallow non-attrset RHS runs pure-Nix recursion instead of `//` {#perf085}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF085` (`recursive-update-shallow-rhs`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF085]` |

## Why it hurts

`lib.recursiveUpdate` is implemented in pure Nix via `lib.recursiveUpdateUntil` (`zipAttrsWith` + recursive `isAttrs` checks on every key). When either side is `{ }`, or when every value on the right-hand side is provably a non-attrset (scalar, list, string, path, lambda, or non-attrset builtin), recursive descent never happens—yet the evaluator still allocates closure `Env` frames, `zipAttrsWith` value lists, and predicate thunks for every single attribute in both sets.

Replacing it with native `//` executes a single C++ / Rust primitive merge over sorted binding arrays (`ExprOpUpdate`), cutting allocations by 67%–99.9%, eliminating 91%–100% of thunks, and running ~2x faster in both C++ Nix and `iets`.

## Before (slow)

```nix
lib.recursiveUpdate base {
  enable = true;
  port = 8080;
  tags = [ "web" "prod" ];
}
```

## After (fast)

```nix
base // {
  enable = true;
  port = 8080;
  tags = [ "web" "prod" ];
}
```

## When to ignore / Edge cases

- **Nested attrsets on RHS**: If any right-hand value can evaluate to an attrset that must merge deeply with a matching attrset in `lhs`, `lib.recursiveUpdate` is semantically different from `//` (which overwrites the entire nested attrset). `PERF085` only fires when either operand is `{ }` or every RHS binding value is statically provably non-attrset.
- **Type checks on empty merges**: `lib.recursiveUpdate { } rhs` and `lib.recursiveUpdate lhs { }` only validate attrset-ness lazily when forced; unwrapping to `rhs` / `lhs` is safe whenever both operands are known attrsets.
- Suppress with `# nixperf: ignore[PERF085]` if you intentionally rely on `recursiveUpdate` for uniform combinator style.

## See also

[PERF002](#perf002), [PERF004](#perf004), [PERF061](#perf061), [PERF096](#perf096), [RT001](#rt001)
