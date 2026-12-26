# PERF041: `head (reverseList xs)` allocates a full reversed copy just to get the last element {#perf041}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF041` |
| **Slug** | `head-of-reverse-list` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF041]` |

## Why it hurts

Nix lists are contiguous `O(1)` random-access arrays, yet `builtins.head (lib.reverseList xs)` calls `lib.reverseList` (`builtins.genList (i: elemAt xs (l - i - 1)) l`), allocating a brand-new `n`-element array and `n` `elemAt` thunks solely to read index `0` of the reversed copy:

- **C++ Nix**: Measured across `n = 5..500`, indexing directly with `builtins.elemAt xs (builtins.length xs - 1)` (or `lib.last xs`) cuts **63%–92% GC allocations** and **28%–58% thunks**, turning `O(n)` allocation into `O(1)` lookup.
- **`iets`**: The entire `n`-element reversed array and its `n - 1` unused `elemAt` thunks remain permanently pinned in bump-allocated worker arenas without mid-eval GC ([RT031](#rt031)).

## Before (slow)

```nix
# Allocates an O(n) reversed list just to read the final element
builtins.head (lib.reverseList parts)
```

## After (fast)

```nix
# O(1) direct random-access indexing with zero list allocation (works without `lib`)
builtins.elemAt parts (builtins.length parts - 1)

# Equivalent helper when `lib` is in scope:
lib.last parts
```

## When to ignore / Edge cases

- **Empty lists**: Both `builtins.head (lib.reverseList [ ])` and `builtins.elemAt [ ] (0 - 1)` / `lib.last [ ]` throw an evaluation error on empty lists (though the exact error message text differs).
- **`lib` in scope**: Prefer `builtins.elemAt xs (builtins.length xs - 1)` in standalone files where `lib` is not in scope, or when `xs` is a simple variable (if `xs` is a complex expression, bind it once with `let` or use `lib.last xs` so `xs` is not evaluated twice). Suppress unusual cases with `# nixperf: ignore[PERF041]`.

## See also

[RT031](#rt031), [PERF025](#perf025), [PERF234](#perf234)
