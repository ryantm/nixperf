# PERF117: `lib.getAttrs` with a static literal list runs pure-Nix `genAttrs`/`listToAttrs` instead of `inherit` {#perf117}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF117` |
| **Slug** | `get-attrs-static-list` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF117]` |

## Overview

`lib.getAttrs names attrs` is implemented in pure Nix as `lib.genAttrs names (name: attrs.${name})`, which allocates a list of `{ name; value; }` attrsets, performs dynamic lookups, and calls `builtins.listToAttrs`.

## Why this is slow

When `names` is a static literal list of strings (`[ "a" "b" "c" ]`), native Nix `{ inherit (attrs) a b c; }` constructs the exact same attribute set in C++ with **72%–94% fewer GC allocations**, **40% fewer thunks**, **82% fewer `Env` frames**, and **91% fewer function calls**.

## Bad

```nix
lib.getAttrs [ "name" "version" "src" ] drv
```

## Good

```nix
{ inherit (drv) name version src; }
```

## How to fix

Replace `lib.getAttrs [ "a" "b" ] s` with `{ inherit (s) a b; }`. Run `nixperf lint -fix` to apply automatically.

## Related

[PERF045](#perf045), [PERF035](#perf035)
