# PERF024: Nested `builtins.replaceStrings` calls allocate intermediate strings {#perf024}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF024` |
| **Slug** | `chained-replace-strings` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | No (manual refactor) |
| **Suppress** | `# nixperf: ignore[PERF024]` |

## Overview

Nesting multiple `builtins.replaceStrings` calls allocates and scans a fresh string at every layer.

## Why this is slow

Each `builtins.replaceStrings` scans the entire input string and allocates a new output string. Combining independent replacements into one call performs a single pass.

**Evaluation impact:** Extra string allocations and repeated linear scans over large texts.

## Bad

```nix
builtins.replaceStrings [ "a" ] [ "x" ] (
  builtins.replaceStrings [ "b" ] [ "y" ] s
)
```

## Good

```nix
builtins.replaceStrings [ "a" "b" ] [ "x" "y" ] s
```

## How to fix

Merge independent nested `replaceStrings` calls into a single `builtins.replaceStrings fromList toList s`.

## Caveats

Do not merge if the outer replacement intentionally matches characters produced by the inner replacement (sequential chaining).

## Related

[PERF003](#perf003)
