# PERF082 — `types.either` / `types.oneOf` checks a complex composite type before a cheap scalar type {#perf082}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF082` (`module-types-either-or-oneof`) |
| **Severity** | `warning` |
| **Category** | `nixpkgs` |
| **Auto-fixable** | Yes (`nixperf lint -fix` for provably disjoint `lib.types.either`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF082]` |

## Why it hurts

In NixOS and Home Manager module options, `lib.types.either t1 t2` and `lib.types.oneOf [ t1 t2 ... ]` test each candidate type's `.check` predicate sequentially from left to right. Placing an expensive composite type (`submodule`, `attrsOf`, `lazyAttrsOf`, `listOf`, `attrs`) before a cheap disjoint scalar (`str`, `int`, `bool`, `path`, `package`, `float`) forces the module system to evaluate the composite check on every scalar definition before falling back.

- **C++ Nix:** During `lib.evalModules`, composite `.check` predicates construct nested check closures and inspect attrset/list structures, allocating extra thunks and Boehm GC objects before rejecting a scalar (such as a plain string) and finally testing `builtins.isString`. Putting cheap disjoint scalars first short-circuits in O(1) on scalar values.
- **`iets`:** Eliminates the failed composite `.check` thunk subgraphs and closure frames from bump-allocated worker arenas across every option definition in `evalModules`.

Benchmarked in `lib.evalModules` across `n = 5..200` elements:
- `types.either (types.submodule ...) types.str` → `types.either types.str (types.submodule ...)`: **-16.9% GC allocations, -29.6% thunks**.
- `types.either (types.attrsOf types.str) types.str` → `types.either types.str (types.attrsOf types.str)`: **-11.9% GC allocations, -21.9% thunks**.

Occurs **6 times** across `nixpkgs` with 100% precision.

## Before (slow)

```nix
{
  options.myService.endpoint = lib.mkOption {
    type = lib.types.either (lib.types.attrsOf lib.types.str) lib.types.str;
  };
}
```

## After (fast)

```nix
{
  options.myService.endpoint = lib.mkOption {
    type = lib.types.either lib.types.str (lib.types.attrsOf lib.types.str);
  };
}
```

## When to ignore / Edge cases

- **Overlapping types (do NOT reorder):** Reordering is only semantics-preserving when the two types are **disjoint** (no value satisfies both `t1.check` and `t2.check`). Never reorder overlapping types such as `types.package` vs `types.attrsOf ...` (a derivation *is* an attrset!) or `types.path` vs `types.str` with coerced types, because `either`/`oneOf` merges using the *first* matching branch. `nixperf lint -fix` only auto-rewrites provably disjoint pairs.
- **Composite-heavy workloads:** If 99% of real definitions use the composite branch and the scalar branch is a rare fallback, testing the scalar first adds only a single O(1) `builtins.isString`/`isInt`/`isBool` check (nanoseconds), which is still practically free. Suppress exceptions with `# nixperf: ignore[PERF082]`.

## See also

[PERF070](#perf070), [PERF084](#perf084), [RT026](#rt026)
