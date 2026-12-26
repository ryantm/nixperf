# PERF238 — `elem`/`any`/`all` over `concatLists`/`concatMap` flattens the entire list instead of short-circuiting per sublist {#perf238}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF238` (`catamorphism-quantifier-concat-fusion`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |

## Why it hurts

By Bird-Meertens catamorphism fusion, list quantifiers distribute over flattening:

- `builtins.elem x (builtins.concatLists xss)` ≡ `builtins.any (builtins.elem x) xss`
- `builtins.any p (builtins.concatLists xss)` ≡ `builtins.any (builtins.any p) xss`
- `builtins.all p (builtins.concatLists xss)` ≡ `builtins.all (builtins.all p) xss`
- And the equivalent `builtins.concatMap` forms (`builtins.any (g: builtins.any p (f g)) groups`).

Because `builtins.concatLists` and `builtins.concatMap` eagerly allocate and copy every sublist into one flat `O(N)` array before `elem`/`any`/`all` inspects index 0, the unfused form defeats short-circuiting and allocates a huge throwaway array.

- **C++ Nix**: Fusing cuts **up to 85.2% of value allocations** and **86%–95% of function calls and `Env` frames** on early matches/failures, with **0.0% overhead** even on a worst-case full scan.
- **`iets` (`iets-amplified`)**: Eliminating the flattened array avoids permanent bump-arena allocations that would otherwise stay in peak RSS until exit.

## Before (slow)

```nix
{
  found = builtins.elem target (builtins.concatLists groups);
  anyOn = builtins.any (x: x.enable) (builtins.concatMap (g: g.items) groups);
  allOk = builtins.all isValid (builtins.concatLists batches);
}
```

## After (fast)

```nix
{
  found = builtins.any (builtins.elem target) groups;
  anyOn = builtins.any (g: builtins.any (x: x.enable) g.items) groups;
  allOk = builtins.all (builtins.all isValid) batches;
}
```

## When to ignore / Edge cases

- **Early termination & error semantics**: Because the fused form stops as soon as a deciding element is found in an earlier sublist, later sublists are never forced (which is faster, unless you relied on `concatLists`/`concatMap` throwing a type error if a later sublist wasn't a list).
- **Reused flattened list**: If the flattened list is bound in a `let` and also consumed elsewhere, keep the shared binding instead of recomputing `concatMap` twice; suppress with `# nixperf: ignore[PERF238]`.

## See also

[PERF008](#perf008), [PERF037](#perf037), [PERF135](#perf135), [PERF223](#perf223), [RT031](#rt031)
