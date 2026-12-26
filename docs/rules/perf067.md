# PERF067 — Nested `filterAttrs p (filterAttrs q s)` allocates two intermediate attrsets in pure Nix {#perf067}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF067` (`filter-attrs-of-filter-attrs`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` (C++ Nix & `iets`) |
| **Suppress** | `# nixperf: ignore[PERF067]` |

## Why it hurts

Unlike C++ `builtins.filter`, `lib.filterAttrs` is implemented in pure Nix over `builtins.attrNames` + `builtins.concatMap` + `builtins.listToAttrs`. Nesting two `lib.filterAttrs` calls executes that entire pure-Nix pipeline twice back-to-back.

- **C++ Nix:** Each `lib.filterAttrs` allocates an `attrNames` key list, constructs `{ name; value; }` pair attrsets for every surviving key, flattens them, and re-sorts the bindings array via `builtins.listToAttrs`. Fusing `lib.filterAttrs p (lib.filterAttrs q s)` into `lib.filterAttrs (k: v: (q k v) && (p k v)) s` cuts the intermediate `attrNames`, pair lists, and first `listToAttrs` sort completely.
- **`iets`:** Because bump-allocated worker arenas never reclaim dead intermediates mid-eval, the entire first filtered attrset and its temporary `{ name; value; }` pair records permanently bloat arena RSS (`RT031`).

Measured across `n = 50..2000`: **20%–26% fewer GC allocations** and **18%–33% fewer thunks**.

## Before (slow)

```nix
lib.filterAttrs (_: v: v.port < 10000) (lib.filterAttrs (_: v: v.enable) services)
```

## After (fast)

```nix
lib.filterAttrs (_: v: v.enable && v.port < 10000) services
```

## When to ignore / Edge cases

- **Short-circuit order is critical:** Always place the *inner* predicate `q` on the left of `&&` so the outer predicate `p` is never evaluated on entries that `q` rejected (e.g., `v != null && v.enable` or `lib.isDerivation v && !v.meta.broken`). `nixperf lint -fix` preserves this order automatically.
- **Key-only exclusion or intersection:** If one of the filters only checks key membership against a static list or another attrset, native `builtins.removeAttrs` ([PERF031](#perf031)) or `builtins.intersectAttrs` ([PERF032](#perf032)) is even faster than `lib.filterAttrs`.
- Suppress exceptions with `# nixperf: ignore[PERF067]`.

## See also

[PERF031](#perf031), [PERF032](#perf032), [PERF033](#perf033), [PERF043](#perf043), [PERF069](#perf069), [RT031](#rt031)
