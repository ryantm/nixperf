# PERF154: Directly applied `lib.id x` or `lib.const x y` runs pure-Nix combinators for a no-op {#perf154}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF154` |
| **Slug** | `lib-id-const-applied` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF154]` |

## Overview

Applying `lib.id x` or `lib.const x y` directly allocates pure-Nix closures, `Env` frames, and thunks only to return `x` unchanged.

## Why this is slow

Removing redundant `lib.id x` / `lib.const x y` combinator applications eliminates **69%–96% of GC allocations**, **99.8%–100% of thunks**, and **50%–100% of `Env` frames and Nix calls**.

## Bad

```nix
lib.const 42 item
```

## Good

```nix
42
```

## How to fix

Run `nixperf lint -fix` or replace `lib.id x` / `lib.const x y` with `x`.

## Related

[PERF076](#perf076), [PERF153](#perf153)
