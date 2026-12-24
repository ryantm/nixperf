# PERF084: Redundant `lib.mkMerge` on a singleton or disjoint static attrsets {#perf084}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF084` |
| **Slug** | `module-mkmerge-redundant` |
| **Severity** | `warning` |
| **Category** | `nixpkgs` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF084]` |

## Overview

Wrapping a single definition (`lib.mkMerge [ x ]`) or multiple plain attrsets with provably disjoint top-level static keys (`lib.mkMerge [ { a = 1; } { b = 2; } ]`) in `lib.mkMerge` invokes NixOS module multi-layer definition merging unnecessarily.

## Why this is slow

Benchmarked in `lib.evalModules` across `n = 5..100` module definitions:
- Merging 4 disjoint static attrsets via `lib.mkMerge` vs one attrset literal: **-14.2% GC allocations, -9.8% thunks**.
- Singleton `lib.mkMerge [ x ]` vs `x`: **-8.0% to -9.3% GC allocations, -4.3% to -5.3% thunks**.

## Bad

```nix
config.services.demo = lib.mkMerge [
  { enable = true; }
  { port = 8080; }
];
```

## Good

```nix
config.services.demo = {
  enable = true;
  port = 8080;
};
```

## How to fix

Unwrap singleton `lib.mkMerge [ x ]` to `x`, or combine disjoint static attrset literals into a single attrset. Safe deterministic auto-fix via `nixperf lint -fix` (never fires when keys overlap or when `mkIf`/`mkDefault`/dynamic keys are present).

## Related

[PERF070](#perf070), [PERF082](#perf082)
