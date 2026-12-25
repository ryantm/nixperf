# PERF153: Fully applied `lib.flip f a b` allocates 3 curried closures just to swap arguments {#perf153}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF153` |
| **Slug** | `lib-flip-full-application` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF153]` |

## Overview

`lib.flip` is defined in Nixpkgs as `f: a: b: f b a`. When applied to all 3 arguments (such as `lib.flip builtins.map xs (x: ...)`), it allocates three curried closure frames just to swap two argument positions.

## Why this is slow

Inlining `lib.flip f a b` to `f b a` eliminates **41%–99% of GC allocations**, **99.8%–100% of thunks**, and **50% of `Env` frames, calls, and lookups** inside loops, and exposes the underlying `map`/`mapAttrs`/`filterAttrs` call for further optimization.

## Bad

```nix
lib.flip builtins.map xs (x: x + 1)
```

## Good

```nix
builtins.map (x: x + 1) xs
```

## How to fix

Run `nixperf lint -fix` or swap the arguments directly.

## Related

[PERF098](#perf098), [PERF154](#perf154)
