# PERF152: `lib.replicate n x` invokes a pure-Nix wrapper around `builtins.genList` {#perf152}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF152` |
| **Slug** | `lib-replicate-over-genlist` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF152]` |

## Overview

`lib.replicate n x` is defined in Nixpkgs as `n: elem: builtins.genList (_: elem) n`. Calling it directly pays extra pure-Nix currying, `Env`, and thunk allocation overhead over invoking `builtins.genList` directly.

## Why this is slow

Replacing `lib.replicate n x` with `builtins.genList (_: x) n` eliminates **7%–96% of GC allocations**, **99.8% of thunks**, and **33% of `Env` frames and Nix function calls**.

## Bad

```nix
lib.replicate n "x"
```

## Good

```nix
builtins.genList (_: "x") n
```

## How to fix

Run `nixperf lint -fix` or call `builtins.genList (_: x) n` directly.

## Related

[PERF012](#perf012), [PERF098](#perf098), [PERF120](#perf120)
