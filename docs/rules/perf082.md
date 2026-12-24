# PERF082: `types.either` / `types.oneOf` checks a complex composite type before a cheap scalar type {#perf082}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF082` |
| **Slug** | `module-types-either-or-oneof` |
| **Severity** | `warning` |
| **Category** | `nixpkgs` |
| **Auto-Fixable** | Yes (`nixperf lint -fix` for disjoint `types.either`) |
| **Suppress** | `# nixperf: ignore[PERF082]` |

## Overview

In NixOS and Home Manager module options, `lib.types.either t1 t2` tests `t1.check` before `t2.check`. Placing a composite type (`submodule`, `attrsOf`, `lazyAttrsOf`, `listOf`, `attrs`) before a cheap disjoint scalar (`str`, `int`, `bool`, `path`, `package`, `float`) forces the expensive composite check first on every scalar value.

## Why this is slow

Benchmarked in `lib.evalModules` across `n = 5..200` elements:
- `types.either (types.submodule ...) types.str` → `types.either types.str (types.submodule ...)`: **-16.9% GC allocations, -29.6% thunks**.
- `types.either (types.attrsOf types.str) types.str` → `types.either types.str (types.attrsOf types.str)`: **-11.9% GC allocations, -21.9% thunks**.

## Bad

```nix
lib.mkOption {
  type = lib.types.either (lib.types.attrsOf lib.types.str) lib.types.str;
}
```

## Good

```nix
lib.mkOption {
  type = lib.types.either lib.types.str (lib.types.attrsOf lib.types.str);
}
```

## How to fix

Put the cheap disjoint scalar type first. For `lib.types.either`, `nixperf lint -fix` applies this rewrite safely when the two types are provably disjoint. For `lib.types.oneOf`, reorder cheap scalars ahead of composite types.

## Related

[PERF070](#perf070), [PERF084](#perf084)
