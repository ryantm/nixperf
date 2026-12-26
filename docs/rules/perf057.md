# PERF057 — `lib.nameValuePair` inside `listToAttrs (map ...)` or `lib.mapAttrs'` adds per-element closure overhead {#perf057}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF057` (`list-to-attrs-name-value-pair`) |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF057]` |

## Why it hurts

`lib.nameValuePair` is defined in pure Nix as a curried 2-argument function `name: value: { inherit name value; }`. Calling it inside every iteration of `builtins.listToAttrs (builtins.map ...)` or `lib.mapAttrs'` pays two function-call dispatches and intermediate closure allocations just to construct a 2-key literal attrset.

- **C++ Nix:** Each `lib.nameValuePair k v` performs an attribute lookup on `lib` (unless hoisted), allocates two curried application thunks and two closure `Env` frames, and evaluates `inherit name value;` into a 2-binding attrset. Writing `{ name = k; value = v; }` directly compiles to a single `ExprAttrs` literal with zero function calls.
- **`iets`:** Eliminates `2N` curried closure frames and `lib.nameValuePair` dispatch thunks from bump-allocated worker arenas across large package/module maps.

Measured across `n = 5..2000`: **13%–72% fewer GC allocations** and **up to 85% fewer thunks**. Very common in real codebases — appears **232 times** across `nixpkgs` with 100% precision.

## Before (slow)

```nix
{
  byName = builtins.listToAttrs (builtins.map (x: lib.nameValuePair x.name x.val) items);
  prefixed = lib.mapAttrs' (k: v: lib.nameValuePair "x_${k}" v) attrs;
}
```

## After (fast)

```nix
{
  byName = builtins.listToAttrs (builtins.map (x: { name = x.name; value = x.val; }) items);
  prefixed = lib.mapAttrs' (k: v: { name = "x_${k}"; value = v; }) attrs;
}
```

## When to ignore / Edge cases

- **Semantic equivalence:** `{ name = k; value = v; }` is 100% identical in value and laziness to `lib.nameValuePair k v`.
- **Small cold call sites:** Marked `info` because on a 2–3 element one-shot attrset the absolute time saved is microseconds; it matters most inside NixOS module merges, overlay generators, or hot loops over hundreds of entries.
- If a codebase enforces `lib.nameValuePair` as a style convention, suppress with `# nixperf: ignore[PERF057]` or disable `PERF057` in config.

## See also

[PERF010](#perf010), [PERF034](#perf034), [PERF068](#perf068), [RT016](#rt016)
