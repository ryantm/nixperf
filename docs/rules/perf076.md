# PERF076 — No-op or redundant collection transform {#perf076}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF076` (`identity-collection-transform`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF076]` |

## Why it hurts

Wrapping values in identity or information-discarding transforms allocates temporary lists, attrsets, or strings without changing the output:

- `builtins.map (x: x) xs` / `builtins.map lib.id xs` → `xs`
- `builtins.mapAttrs (_: v: v) s` → `s`
- `builtins.concatLists [ ]` / `builtins.concatLists [ xs ]` → `[ ]` / `xs`
- `builtins.length (builtins.map f xs)` / `length (sort cmp xs)` / `length (reverseList xs)` → `builtins.length xs`
- `builtins.length (lib.stringToCharacters s)` → `builtins.stringLength s`
- `builtins.attrNames (builtins.mapAttrs f s)` / `hasAttr k (mapAttrs f s)` → `builtins.attrNames s` / `builtins.hasAttr k s`
- `builtins.elem x (unique/sort/reverseList xs)` / `any`/`all` over `unique`/`sort`/`reverseList` → drop inner transform
- `builtins.toString "lit"` / `replaceStrings [ ] [ ] s` / `removePrefix "" s` / `sublist start 0 xs` → direct value
- `lib.attrVals (builtins.attrNames s) s` → `builtins.attrValues s`

- **C++ Nix:** Each redundant pass allocates a new `Value*` array or `Bindings` table, creates per-element thunks, and increases Boehm GC pressure (and `nrLookups` / string serialization churn, [RT023](#rt023)).
- **`iets`:** All throwaway copies (such as `lib.stringToCharacters s` allocating an `N`-character list just for `length`, or `mapAttrs` before `attrNames`) remain permanently in bump-allocated worker arenas.

Measured across `n = 5..2000`: **42%–50% fewer GC allocations** for `map (x: x)`, **37%–90% fewer** for `length (map ...)`, and **17%–72% fewer** for `attrVals (attrNames s) s` → `attrValues s`. Occurs **8 times** across `nixpkgs`.

## Before (slow)

```nix
{
  same = builtins.map (x: x) items;
  flat = builtins.concatLists [ features ];
  count = builtins.length (builtins.map (d: d.path) devices);
  chars = builtins.length (lib.stringToCharacters token);
  vals = lib.attrVals (builtins.attrNames attrs) attrs;
}
```

## After (fast)

```nix
{
  same = items;
  flat = features;
  count = builtins.length devices;
  chars = builtins.stringLength token;
  vals = builtins.attrValues attrs;
}
```

## When to ignore / Edge cases

- **Type-checking side effects:** Expressions like `builtins.concatLists [ xs ]` or `builtins.map (x: x) xs` implicitly assert that `xs` is a list (throwing if not); removing them skips that redundant check when `xs` is already known to be a list.
- **Unicode vs byte length:** Both `lib.stringToCharacters` (which uses `builtins.substring i 1 s`) and `builtins.stringLength` operate on UTF-8 *bytes*, not Unicode code points, so replacing `length (stringToCharacters s)` with `builtins.stringLength s` is 100% semantically identical.
- **Library unit tests:** Tests intentionally exercising edge cases like `lib.drop 0` or `map id` (e.g., `lib/tests/misc.nix`) should suppress with `# nixperf: ignore[PERF076]`.

## See also

[PERF029](#perf029), [PERF030](#perf030), [PERF049](#perf049), [RT023](#rt023)
