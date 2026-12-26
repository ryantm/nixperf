# PERF223 — `any`/`all` over `filter` allocates an intermediate list instead of fusing into short-circuiting `builtins.any`/`builtins.all` {#perf223}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF223` (`any-all-of-filter`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |

## Why it hurts

`builtins.filter` is strict in the spine of the list: it evaluates `cond` for **all `N` elements** and allocates a brand-new intermediate list of matching elements before `builtins.any` or `builtins.all` can even inspect element 0. Fusing the condition directly into `builtins.any` (`cond && pred`) or `builtins.all` (`!cond || pred`) eliminates the intermediate list completely and restores early short-circuit termination on the very first deciding element.

- **C++ Nix**: Cuts **50% of thunks** and **33%–96% of function calls and `Env` allocations**, with the largest wins when an early element satisfies `any` or falsifies `all`.
- **`iets` (`iets-amplified`)**: Eliminating the intermediate `builtins.filter` list avoids permanent bump-arena allocations that `iets` cannot reclaim during evaluation, directly reducing peak RSS.

## Before (slow)

```nix
{
  hasBig = builtins.any (x: x > 10) (builtins.filter (x: x > 5) xs);
  allValid = builtins.all isValid (builtins.filter (x: x.enable) items);
}
```

## After (fast)

```nix
{
  hasBig = builtins.any (x: (x > 5) && (x > 10)) xs;
  allValid = builtins.all (x: !(x.enable) || (isValid x)) items;
}
```

## When to ignore / Edge cases

- **Short-circuit & error semantics**: Both `&&` and `||` in Nix are short-circuiting, so `pred` is still never evaluated when `cond` is `false`. However, because the fused form stops scanning `xs` as soon as a deciding element is found, it will **not** evaluate `cond` on later elements—which is faster, unless you intentionally relied on `filter` throwing an error on a malformed element later in `xs`.
- **Shared filtered list**: If the filtered list is reused multiple times via a `let` binding, do not fuse—computing `filter` once and reusing it avoids re-evaluating `cond` (suppress with `# nixperf: ignore[PERF223]` if needed).

## See also

[PERF006](#perf006), [PERF037](#perf037), [PERF135](#perf135), [PERF238](#perf238), [RT031](#rt031)
