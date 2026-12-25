# PERF142: `if builtins.hasAttr k s then builtins.getAttr k s else default` performs two lookups instead of `s.${k} or default` {#perf142}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF142` |
| **Slug** | `if-has-attr-get-attr-over-or` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF142]` |

## Overview

Testing membership with `builtins.hasAttr k s` and then fetching with `builtins.getAttr k s` in an `if`/`else` executes two primop calls and two attribute binary searches.

## Why this is slow

Nix's native `s.${k} or default` (or `s.k or default` for static keys) performs a single attribute lookup with an inline fallback, cutting **50% of attribute lookups** with identical semantics.

## Bad

```nix
if builtins.hasAttr key table then builtins.getAttr key table else throw "missing"
```

## Good

```nix
table.${key} or (throw "missing")
```

## How to fix

Run `nixperf lint -fix` or replace with `s.${k} or default` (parenthesizing non-atomic defaults).

## Related

[PERF045](#perf045), [PERF117](#perf117)
