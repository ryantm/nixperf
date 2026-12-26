# PERF125: `lib.concatMapAttrs` returning single `{ ${k} = ...; }` instead of `builtins.mapAttrs` / `lib.filterAttrs` {#perf125}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF125` |
| **Slug** | `concat-map-attrs-over-map-or-filter` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | iets-amplified (C++ Nix & iets) |
| **Suppress** | `# nixperf: ignore[PERF125]` |

## Why it hurts

`lib.concatMapAttrs f s` is defined in Nixpkgs as `builtins.foldl' (a: b: a // b) {} (attrValues (mapAttrs f s))` (or `zipAttrsWith` merge in older variants). When the callback only ever emits a single entry using the original key — `{ ${k} = expr; }`, `lib.optionalAttrs cond { ${k} = expr; }`, or `if cond then { ${k} = expr; } else { }` — it allocates a brand-new singleton attrset per key, materializes an intermediate list of attrsets, and then merges them back together.

In **C++ Nix**, this adds **69%–99% extra GC allocations**, **70%–100% more thunks**, and **50%–75% more `Env` frames and function calls** compared to `builtins.mapAttrs` / `lib.filterAttrs`. In **`iets`**, the impact is amplified because bump-allocated worker arenas do not reclaim dead intermediate singleton attrsets or fold-accumulated attrset copies mid-evaluation, permanently inflating peak RSS.

## Before (slow)

```nix
# Unconditional 1-to-1 mapping
lib.concatMapAttrs (n: v: { ${n} = v.package; }) charts

# Conditional filtering + mapping
lib.concatMapAttrs (n: v: lib.optionalAttrs v.enable { ${n} = v.package; }) charts
```

## After (fast)

```nix
# Direct C++ mapAttrs preserves the sorted attrset layout without merges
builtins.mapAttrs (n: v: v.package) charts

# Filter first, then map directly
builtins.mapAttrs (n: v: v.package) (lib.filterAttrs (n: v: v.enable) charts)
```

## When to ignore / Edge cases

- **Multi-key or renamed outputs**: When a callback genuinely emits 0, 1, or multiple *different* keys per input entry, `lib.concatMapAttrs` is appropriate (and `nixperf` will not flag it).
- **Laziness of `cond`**: In `builtins.mapAttrs f (lib.filterAttrs p s)`, `filterAttrs` forces `p k v` for every key to determine which keys exist — the same strictness as `concatMapAttrs` forcing the `if`/`optionalAttrs` condition to build the merged attrset keys. Value thunks remain lazy in both forms.
- Suppress specific cases with `# nixperf: ignore[PERF125]`.

## See also

[PERF002](#perf002), [PERF034](#perf034), [PERF113](#perf113), [PERF129](#perf129)
