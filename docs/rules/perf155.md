# PERF155: Adjacent `lib.optionals` concatenations with the same condition allocate extra lists {#perf155}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF155` |
| **Slug** | `chained-same-cond-optionals` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF155]` |

## Overview

Chaining adjacent `lib.optionals cond [ a ] ++ lib.optionals cond [ b ]` calls guarded by the same condition `cond` evaluates `cond` repeatedly, invokes pure-Nix `optionals` multiple times, and allocates intermediate lists via `++`.

## Why this is slow

Merging adjacent literal-list `optionals` calls with the same condition eliminates **31%–76% of GC allocations**, **8%–44% of thunks**, **38%–40% of `Env` frames and Nix calls**, and **49%–50% of lookups**.

## Bad

```nix
base ++ lib.optionals cfg.enable [ a ] ++ lib.optionals cfg.enable [ b ]
```

## Good

```nix
base ++ lib.optionals cfg.enable [ a b ]
```

## How to fix

Run `nixperf lint -fix` or combine adjacent same-condition `lib.optionals` list literals into a single call.

## Related

[PERF038](#perf038), [PERF145](#perf145), [PERF149](#perf149)
