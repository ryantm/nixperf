# PERF084 — Redundant `lib.mkMerge` on a singleton or disjoint static attrsets {#perf084}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF084` (`module-mkmerge-redundant`) |
| **Severity** | `warning` |
| **Category** | `nixpkgs` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF084]` |

## Why it hurts

`lib.mkMerge` wraps its argument in `{ _type = "merge"; contents = [ ... ]; }`, forcing `lib.modules.dischargeProperties` and `lib.modules.pushDownProperties` to walk an extra wrapper layer and splice definitions during `evalModules`. When given a singleton list (`lib.mkMerge [ x ]`), nested `lib.mkMerge` calls, or plain non-recursive attrsets whose top-level static keys are provably disjoint, that wrapper performs pure overhead with zero semantic benefit.

Across C++ Nix (Boehm GC) and `iets` (bump-allocated worker arenas with no mid-eval GC), redundant `mkMerge` layers account for 8%–14% extra allocations and 5%–10% more module-merge thunks—amplified across large NixOS configurations where every module option traverses the merge pipeline.

## Before (slow)

```nix
{ lib, ... }:
{
  config = lib.mkMerge [
    { services.openssh.enable = true; }
    { networking.firewall.enable = true; }
  ];
}
```

## After (fast)

```nix
{ ... }:
{
  config = {
    services.openssh.enable = true;
    networking.firewall.enable = true;
  };
}
```

## When to ignore / Edge cases

- **Overlapping keys or dynamic conditions**: `lib.mkMerge` *is* necessary when combining `lib.mkIf` blocks or two attrsets that define the same top-level key (e.g. both define `services.nginx` or `systemd.services`). The linter only flags singletons, nested `mkMerge` lists, and plain attrsets with provably disjoint single-segment static keys.
- **Module-system unit tests**: Tests specifically exercising `lib.mkMerge` behavior (e.g. `lib/tests/misc.nix` in Nixpkgs) should suppress with `# nixperf: ignore[PERF084]`.
- **Laziness**: Merging disjoint static attrsets into one literal preserves exact key laziness and avoids allocating intermediate `_type = "merge"` records.

## See also

[PERF070](#perf070), [PERF082](#perf082), [PERF116](#perf116), [RT026](#rt026)
