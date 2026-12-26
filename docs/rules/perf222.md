# PERF222 — `lib.filterAttrs (k: _: k == "key") s` scans all keys in O(n) instead of O(log n) lookup {#perf222}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF222` (`filter-attrs-single-key-eq`) |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |

## Why it hurts

`lib.filterAttrs` is implemented in pure Nix as `builtins.listToAttrs (builtins.concatMap ... (builtins.attrNames s))`. Filtering an attrset for a single key `k == "key"` forces `builtins.attrNames s` (allocating an `O(n)` string list), evaluates the predicate closure on every key in `s`, allocates intermediate `{ name; value; }` attrsets, and rebuilds the result via `builtins.listToAttrs`—turning an `O(log n)` binary search (`s ? key`) into an `O(n)` scan plus allocation storm.

- **C++ Nix**: Generates `O(n)` thunks, closure `Env` frames, and temporary lists/sets that trigger Boehm GC cycles (measured **-73% to -86% GC allocations**, **-90% to -96% thunks**, and **-89% to -98% function calls**).
- **`iets` (`iets-amplified`)**: Because `iets` uses a bump-allocated worker arena with no mid-eval GC, the entire `O(n)` key list and intermediate `concatMap` allocations stay permanently resident in peak RSS until evaluation finishes.

## Before (slow)

```nix
# Walks every key in cfg.profiles just to extract "default" if present
lib.filterAttrs (k: _: k == "default") cfg.profiles
```

## After (fast)

```nix
if cfg.profiles ? default then
  { inherit (cfg.profiles) default; }
else
  { }
```

## When to ignore / Edge cases

- **Non-identifier or dynamic keys**: If the target key is not a valid Nix identifier (e.g. `"foo.bar"` or a dynamic variable `targetKey`), use `if builtins.hasAttr k s then { ${k} = s.${k}; } else { }` (the auto-fixer handles non-identifier keys safely).
- **Laziness preserved**: Both `lib.filterAttrs (k: _: k == "key") s` and `if s ? key then { inherit (s) key; } else { }` check only key membership without forcing any attribute values in `s`.
- **Suppression**: If you intentionally want to keep `filterAttrs` for uniformity with adjacent multi-predicate filters on a tiny attrset, use `# nixperf: ignore[PERF222]`.

## See also

[PERF031](#perf031), [PERF032](#perf032), [PERF117](#perf117), [RT014](#rt014), [RT031](#rt031)
