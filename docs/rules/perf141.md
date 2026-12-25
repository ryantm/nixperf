# PERF141: `if lib.hasPrefix p s then lib.removePrefix p s else s` checks the prefix/suffix twice {#perf141}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF141` |
| **Slug** | `redundant-has-prefix-suffix-before-remove` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF141]` |

## Overview

Guarding `lib.removePrefix p s` with `if lib.hasPrefix p s then ... else s` (or `lib.removeSuffix` with `lib.hasSuffix`) repeats the exact same check that `removePrefix`/`removeSuffix` already performs internally.

## Why this is slow

`lib.removePrefix p s` and `lib.removeSuffix suf s` are defined in Nixpkgs to call `hasPrefix`/`hasSuffix` and return `s` unchanged when absent. Removing the redundant `if` cuts **17%–87% of GC allocations**, **11%–30% of thunks**, and **25%–29% of `Env` frames and Nix function calls**.

## Bad

```nix
if lib.hasPrefix "pub-" p.name then lib.removePrefix "pub-" p.name else p.name
```

## Good

```nix
lib.removePrefix "pub-" p.name
```

## How to fix

Run `nixperf lint -fix` or call `lib.removePrefix` / `lib.removeSuffix` directly.

## Related

[PERF094](#perf094), [PERF114](#perf114)
