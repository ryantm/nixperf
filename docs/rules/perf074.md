# PERF074: `builtins.elem x [ a ]` or `builtins.elem x [ ]` invokes list membership primop for a 0–1 element literal {#perf074}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF074` |
| **Slug** | `elem-singleton-or-empty-list` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF074]` |

## Overview

Testing `builtins.elem x [ a ]` allocates a 1-element list and dispatches the `elem` primop where direct equality `x == a` suffices; `builtins.elem x [ ]` is always `false`.

## Why this is slow

In hot `filter` or `map` callbacks, allocating a 1-element list `[ a ]` and invoking `builtins.elem` on every iteration creates extra list and thunk allocations compared to the native `==` operator.

**Evaluation impact:** Measured across n=5..2000: **17%–45% less GC allocation** and **71%–99.9% fewer thunks**.

## Bad

```nix
builtins.elem reason [ "unsupported" ]
builtins.elem item [ ]
```

## Good

```nix
reason == "unsupported"
false
```

## How to fix

Replace `builtins.elem x [ a ]` with `x == a` and `builtins.elem x [ ]` with `false`. Safe deterministic rewrite via `nixperf lint -fix`.

## Related

[PERF005](#perf005), [PERF036](#perf036)
