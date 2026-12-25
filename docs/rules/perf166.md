# PERF166: `lib.filterAttrs` testing `other ? ${k}` / `hasAttr k other` instead of C++ `intersectAttrs`/`removeAttrs` {#perf166}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF166` |
| **Slug** | `filter-attrs-has-attr-over-intersect` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF166]` |

## Overview

Filtering an attribute set by testing whether each key exists in another attribute set (`lib.filterAttrs (k: _: other ? ${k}) s` or `!(other ? ${k})`) runs pure-Nix `attrNames`, closure dispatch, `filter`, and `listToAttrs` instead of native C++ `builtins.intersectAttrs` or `builtins.removeAttrs`.

## Why this is slow

Replacing positive key-intersection with `builtins.intersectAttrs other s` (or negated difference with `builtins.removeAttrs s (builtins.attrNames other)`) eliminates **77%–97% of GC allocations**, **99.8%–100% of thunks**, **100% of `Env` frames and Nix calls**, and **75%–88% of lookups**.

## Bad

```nix
lib.filterAttrs (k: _: allowed ? ${k}) attrs
lib.filterAttrs (k: _: !(blocked ? ${k})) attrs
```

## Good

```nix
builtins.intersectAttrs allowed attrs
builtins.removeAttrs attrs (builtins.attrNames blocked)
```

## How to fix

Run `nixperf lint -fix` or use `builtins.intersectAttrs` / `builtins.removeAttrs`.

## Related

[PERF031](#perf031), [PERF032](#perf032), [PERF039](#perf039)
