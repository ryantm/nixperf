# PERF037: `any`/`all` over `map` allocates an intermediate list instead of fusing into `builtins.any`/`builtins.all` {#perf037}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF037` |
| **Slug** | `elem-any-all-of-map` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF037]` |

## Why it hurts

Calling `builtins.any pred (builtins.map f xs)` or `builtins.all pred (builtins.map f xs)` forces `builtins.map` to allocate a full `n`-element array of application thunks up front before `any`/`all` inspects even element `0`:

- **C++ Nix**: Measured across `n = 5..500`, fusing into `builtins.any (x: pred (f x)) xs` / `builtins.all (x: pred (f x)) xs` eliminates **41%–87% GC allocations**, **60%–99% thunks** ([RT009](#rt009)), and up to **46% CPU** on early matches — and simplifies `any (x: x) (map check xs)` straight to `builtins.any check xs`.
- **`iets`**: The intermediate `map` list and all unforced trailing element thunks remain permanently resident in bump-allocated worker arenas without mid-eval GC ([RT031](#rt031)), amplifying the RSS savings of fusion.

See [PERF135](#perf135) for the related `builtins.elem target (builtins.map f xs)` pattern.

## Before (slow)

```nix
# Allocates an entire mapped list even if element 0 decides the answer
builtins.any (x: x) (builtins.map checkItem items)

builtins.all isValid (builtins.map (e: e.value) entries)
```

## After (fast)

```nix
# Zero intermediate list allocation; short-circuits on the first deciding element
builtins.any checkItem items

builtins.all (e: isValid e.value) entries
```

## When to ignore / Edge cases

- **Semantic equivalence**: Both forms short-circuit on the same deciding element and never force `f x` for trailing elements; fusion is strictly better in both time and memory.
- **Reused mapped list**: Only keep `map` separate if the mapped list is bound to a `let` variable and consumed by multiple expressions. Suppress rare cases with `# nixperf: ignore[PERF037]`.

## See also

[RT009](#rt009), [RT031](#rt031), [PERF006](#perf006), [PERF036](#perf036), [PERF135](#perf135), [PERF234](#perf234), [PERF238](#perf238)
