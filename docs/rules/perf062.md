# PERF062: `lib.imap0` / `lib.imap1` ignores the index parameter instead of using `builtins.map` {#perf062}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF062` |
| **Slug** | `imap-unused-index` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF062]` |

## Overview

`lib.imap0 (_: v: body) xs` and `lib.imap1 (_: v: body) xs` never reference the index parameter, yet pay pure-Nix `genList` + `elemAt` indexing overhead on every element.

## Why this is slow

`lib.imap0` and `lib.imap1` are implemented in pure Nix as `builtins.genList (ind: f ind (builtins.elemAt list ind)) (builtins.length list)`, creating an index integer, a bounds-checked `elemAt` lookup, and a curried 2-argument function application per element. Native `builtins.map (v: body) xs` iterates directly in C++.

**Evaluation impact:** Measured across n=5..2000: **40%–95% less GC allocation** and **95%–99.9% fewer thunks**.

## Bad

```nix
lib.imap0 (_: item: item.name) items
```

## Good

```nix
builtins.map (item: item.name) items
```

## How to fix

Replace with `builtins.map (v: body) xs`. Safe deterministic rewrite via `nixperf lint -fix`.

## Related

[PERF012](#perf012), [PERF040](#perf040)
