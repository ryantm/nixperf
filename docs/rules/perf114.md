# PERF114: Redundant non-empty guard in `lib.optionals`/`optionalString`/`optionalAttrs` {#perf114}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF114` |
| **Slug** | `redundant-nonempty-optional-guard` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF114]` |

## Overview

Patterns like `lib.optionals (xs != [ ]) xs`, `lib.optionals (xs != [ ]) (map f xs)`, `lib.optionalString (s != "") s`, `lib.optionalString (xs != [ ]) (concatStringsSep sep xs)`, and `lib.optionalAttrs (s != { }) s` add an equality check and a curried pure-Nix `optional*` call even though the guarded expression already evaluates to the empty list, string, or attrset when its input is empty.

## Why this is slow

Removing the redundant guard eliminates pure-Nix closure allocation and redundant equality checks, cutting GC allocations by **31%–73%**, thunks by **94%–99.9%**, and closure `Env` frames by **50%–67%**.

## Bad

```nix
lib.optionals (cfg.labels != [ ]) (map (l: "--label=${l}") cfg.labels)
lib.optionalString (cfg.extraConfig != "") cfg.extraConfig
```

## Good

```nix
map (l: "--label=${l}") cfg.labels
cfg.extraConfig
```

## How to fix

Remove the redundant `optionals`/`optionalString`/`optionalAttrs` wrapper. Run `nixperf lint -fix` to simplify automatically.

## Related

[PERF068](#perf068), [PERF076](#perf076)
