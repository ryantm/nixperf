# PERF120: `lib.singleton x` invokes a pure-Nix function call instead of `[ x ]` {#perf120}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF120` |
| **Slug** | `lib-singleton-over-list-literal` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF120]` |

## Overview

`lib.singleton x` is defined in `lib/lists.nix` as `x: [ x ]`. When applied directly to an argument (as opposed to being passed as a first-class function value), it adds a pure-Nix function call and closure `Env` allocation over a native `[ x ]` list literal.

## Why this is slow

Inside hot loops or module lists, replacing `lib.singleton x` with `[ x ]` cuts closure `Env` frames and function calls by **50%** and GC allocations by **~22%**.

## Bad

```nix
lib.singleton pkg
```

## Good

```nix
[ pkg ]
```

## How to fix

Replace `lib.singleton x` with `[ x ]`. Run `nixperf lint -fix` to rewrite automatically.

## Related

[PERF098](#perf098), [PERF068](#perf068)
