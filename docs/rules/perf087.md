# PERF087: `mapAttrsRecursive`/`filterAttrsRecursive`/`collect` on `pkgs`/`nixpkgs` descends into derivations {#perf087}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF087` |
| **Slug** | `unbounded-recursive-attrset-walk` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF087]` |

## Overview

Calling `lib.mapAttrsRecursive`, `lib.filterAttrsRecursive`, or `lib.collect` directly on `pkgs`, `nixpkgs`, `final`, `prev`, `super`, or `self` walks recursively into every nested package set and derivation attribute without stopping at derivations.

## Why this is slow

Derivations in Nixpkgs are attrsets containing `pkgs`, `out`, `drvAttrs`, `override`, and recursive references back into the full package set. An unbounded recursive walk forces evaluation of thousands of unrelated packages and frequently triggers stack overflows or multi-gigabyte OOM crashes.

## Bad

```nix
lib.mapAttrsRecursive (path: v: v) pkgs
```

## Good

```nix
lib.mapAttrsRecursiveCond (as: !(lib.isDerivation as)) (path: v: v) myPackageSubset
```

## How to fix

Use `lib.mapAttrsRecursiveCond (as: !(lib.isDerivation as))` (or `lib.recurseIntoAttrs` guards) and narrow the traversal to the specific sub-attrset you need.

## Related

[PERF070](#perf070), [PERF085](#perf085)
