# PERF018: Nested or wide `with` scope degrades lookup performance and GC {#perf018}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF018` |
| **Slug** | `expensive-with-scope` |
| **Severity** | `warning` |
| **Category** | `scope` |
| **Auto-Fixable** | No (manual refactor) |
| **Suppress** | `# nixperf: ignore[PERF018]` |

## Overview

Nested `with` expressions or `with` wrapping large scopes/lambdas force dynamic runtime attribute lookups (`nrLookups`) and pin entire attrsets in closure environments.

## Why this is slow

Lexically bound variables (`let`, function arguments) are resolved at parse/compile time to O(1) `Env` array offsets. Identifiers resolved through `with` must search the dynamic `with` attrset chain at runtime (`nrLookups`), and any lambda inside `with pkgs;` retains a pointer to the entire `pkgs` attrset in its closure environment.

**Evaluation impact:** Slower variable lookups and higher retained memory across closures; surfaces as [RT008](#rt008).

## Bad

```nix
with pkgs;
with lib;
{
  packages = [ hello git ];
  cfg = mkIf true { };
}
```

## Good

```nix
let
  inherit (pkgs) hello git;
  inherit (lib) mkIf;
in
{
  packages = [ hello git ];
  cfg = mkIf true { };
}
```

## How to fix

Replace nested or wide `with` scopes with `let inherit (pkgs) ...; in` or qualified references (`pkgs.hello`, `lib.mkIf`).

## Caveats

Short leaf package lists like `with pkgs; [ git ripgrep ]` without lambdas are generally harmless and not flagged unless nested.

## Related

[RT008](#rt008), [PERF019](#perf019)
