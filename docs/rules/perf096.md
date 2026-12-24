# PERF096: Chained `//` updates of adjacent plain attrset literals allocate intermediate attrsets {#perf096}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF096` |
| **Slug** | `chained-literal-attrset-update` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF096]` |

## Overview

Chaining `//` across adjacent plain non-recursive attrset literals with disjoint static keys (`base // { a = 1; } // { b = 2; }` or `{ a = 1; } // { b = 2; }`) constructs intermediate attrsets and copies existing bindings at every `//` step.

## Why this is slow

Each `//` allocates a new sorted binding array and copies all entries from its left-hand operand. Merging adjacent disjoint attrset literals cuts both attrset allocations and `nrOpUpdateValuesCopied`:
- Benchmarked across `n = 50..2000` (`base // { a = 1; } // { b = 2; } // { c = 3; }` → `base // { a = 1; b = 2; c = 3; }`): **-15.2% to -38.3% GC Alloc**.

## Bad

```nix
base // { a = 1; } // { b = 2; } // { c = 3; }
```

## Good

```nix
base // { a = 1; b = 2; c = 3; }
```

## How to fix

Combine adjacent disjoint plain attrset literals into a single attrset literal. Safe deterministic auto-fix via `nixperf lint -fix` (never merges when keys overlap or when `rec`/`inherit`/dynamic keys are present).

## Related

[PERF002](#perf002), [PERF061](#perf061), [PERF084](#perf084)
