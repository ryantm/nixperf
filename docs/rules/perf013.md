# PERF013: Lazy `foldr` used for strict numeric reduction {#perf013}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF013` |
| **Slug** | `lazy-foldr-accumulator` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF013]` |

## Why it hurts

`lib.foldr` is implemented in pure Nix recursion (`foldr op nul list`). When used for strict numeric reductions (`+`, `*`), it cannot short-circuit and instead builds an `O(n)` right-nested chain of unevaluated thunks `x_0 + (x_1 + (x_2 + ... + 0))` before forcing from the deepest leaf back up:

- **C++ Nix**: Allocates `O(n)` closure environments and application thunks on the Boehm GC heap ([RT009](#rt009)) and consumes `O(n)` evaluator call-stack frames ([RT019](#rt019)), risking stack overflow on lists of a few thousand numbers.
- **`iets`**: Constructs a deep serial thunk dependency graph of depth `n` in bump arenas, preventing parallelism and inflating arena memory, whereas `builtins.foldl'` evaluates the accumulator strictly in a tight native loop with `O(1)` stack.

## Before (slow)

```nix
# Builds an O(n) thunk chain in pure Nix before summing
lib.foldr (x: acc: x + acc) 0 nums
```

## After (fast)

```nix
# Strict native C++ / iets loop with O(1) stack and zero thunk chain
builtins.foldl' (acc: x: acc + x) 0 nums
```

## When to ignore / Edge cases

- **Floating-point associativity**: Integer `+` and `*` are exact and associative, so left- and right-folds produce identical results. Floating-point addition/multiplication can differ in the last ULP when re-associated; if exact right-associative float rounding is required, suppress with `# nixperf: ignore[PERF013]`.
- **Lazy short-circuiting**: Only numeric `+`/`*` reductions are flagged; keep `lib.foldr` for genuinely lazy operators (such as `||`, `&&`, or conditional combinators that may ignore `acc`).

## See also

[RT009](#rt009), [RT019](#rt019), [RT027](#rt027), [PERF026](#perf026), [PERF028](#perf028)
