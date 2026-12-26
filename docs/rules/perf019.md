# PERF019: Unnecessary `rec` attribute set with no self-references {#perf019}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF019` |
| **Slug** | `unnecessary-rec` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF019]` |

## Why it hurts

Declaring `rec { ... }` when no attribute value references any sibling attribute pays recursive-scope overhead for zero benefit:

- **C++ Nix**: Allocates an extra recursive `Env` frame (`envs.bytes`, [RT016](#rt016)) and wraps every attribute expression as a thunk closing over that recursive environment, preventing the evaluator from reusing the enclosing `Env` and increasing Boehm GC retention.
- **`iets`**: Allocates an unnecessary recursive environment/thunk frame in bump arenas and adds extra indirection during IR compilation and thunk evaluation.

## Before (slow)

```nix
# Allocates a recursive Env frame even though neither binding references the other
rec {
  pname = "demo";
  version = "1.2.3";
}
```

## After (fast)

```nix
# Plain attribute set: no recursive Env frame
{
  pname = "demo";
  version = "1.2.3";
}
```

## When to ignore / Edge cases

- **Self-referencing sets**: Only flagged when static scope analysis confirms no attribute body references any sibling binding (including via `inherit` or dynamic keys).
- **Dynamic `with` shadowing**: If a `rec` attribute happens to shadow an outer `with`-bound identifier referenced inside a sibling, it counts as a self-reference; otherwise removing `rec` is 100% semantics-preserving. Suppress edge cases with `# nixperf: ignore[PERF019]`.

## See also

[RT016](#rt016), [PERF018](#perf018), [PERF022](#perf022)
