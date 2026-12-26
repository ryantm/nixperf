# PERF102 — `elem`/`any`/`all`/`length` over `a ++ b` allocates and copies the concatenated list {#perf102}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF102` (`list-concat-in-elem-any-all-length`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF102]` |

## Why it hurts

Because Nix lists are contiguous pointer arrays, `a ++ b` eagerly forces both list heads, allocates a brand-new array of size `len(a) + len(b)`, and copies every element pointer before `elem`, `any`, `all`, or `length` even begins. For `elem`, `any`, and `all`, this also destroys short-circuiting across the boundary: even when the first element of `a` decides the answer, `b` was already forced and copied into a throwaway array.

Distributing the consumer across `a` and `b` (`elem x a || elem x b`, `any f a || any f b`, `all f a && all f b`, `length a + length b`) eliminates the concatenated array completely—saving 29%–99% GC allocations and ~98% thunks in C++ Nix, and preventing permanent dead-array retention in `iets`'s bump-allocated worker arenas.

## Before (slow)

```nix
builtins.elem "network-online.target" (def.wants ++ def.requires ++ def.bindsTo)
```

## After (fast)

```nix
builtins.elem "network-online.target" def.wants
|| builtins.elem "network-online.target" def.requires
|| builtins.elem "network-online.target" def.bindsTo
```

## When to ignore / Edge cases

- **Non-trivial needle or predicate expressions**: Duplicating an expensive computed expression `x` in `elem (expensive) a || elem (expensive) b` would evaluate `expensive` multiple times unless bound in a `let` first. `PERF102` only auto-fixes `elem` when the needle is a cheap pure atom and `any`/`all` when the predicate is a static function reference; otherwise bind `let needle = ...; in` manually.
- **Strictness of `b`**: Short-circuiting `elem x a || elem x b` will no longer force `b` (or verify `b` is a list) if `x` is found in `a`—almost always a strict win, unless a test deliberately expects a type error on `b`.
- Suppress with `# nixperf: ignore[PERF102]`.

## See also

[PERF037](#perf037), [PERF038](#perf038), [PERF238](#perf238), [RT002](#rt002), [RT031](#rt031)
