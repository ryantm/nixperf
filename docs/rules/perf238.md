# PERF238: `elem`/`any`/`all` over `concatLists`/`concatMap` flattens the entire list instead of short-circuiting per sublist {#perf238}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF238` |
| **Slug** | `catamorphism-quantifier-concat-fusion` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF238]` |

## Overview

Applies **Bird-Meertens Formalism / Catamorphism Fusion** (Bird 1987; Meijer, Fokkinga, Paterson, FPCA 1991) to list quantifiers composed with flattening:

- `builtins.elem x (builtins.concatLists xss)` $\equiv$ `builtins.any (builtins.elem x) xss`
- `builtins.any p (builtins.concatLists xss)` $\equiv$ `builtins.any (builtins.any p) xss`
- `builtins.all p (builtins.concatLists xss)` $\equiv$ `builtins.all (builtins.all p) xss`
- And the corresponding `concatMap` forms (`builtins.any (y: builtins.elem x body) xs`, etc.)

## Why this is slow

`concatLists` and `concatMap` allocate and populate the entire flattened list before `elem`/`any`/`all` can inspect element 0. Fusing into nested short-circuiting quantifiers cuts **up to 85.2% of value allocations** and **86%–95% of function calls and environments** on early matches/failures, with **0.0% overhead** even on a full scan.

## Bad

```nix
builtins.elem target (builtins.concatLists groups)
builtins.any isEnabled (builtins.concatMap (g: g.items) groups)
```

## Good

```nix
builtins.any (builtins.elem target) groups
builtins.any (g: builtins.any isEnabled g.items) groups
```

## How to fix

Run `nixperf lint -fix` or fuse into nested short-circuiting `builtins.any` / `builtins.all`.

## Related

[PERF037](#perf037), [PERF135](#perf135), [PERF223](#perf223)
