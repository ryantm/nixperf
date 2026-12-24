# PERF070: `lib.types.attrsOf` on package sets or nested attrsets strictly evaluates every attribute {#perf070}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF070` |
| **Slug** | `strict-attrs-of-in-module-option` |
| **Severity** | `info` |
| **Category** | `nixpkgs` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF070]` |

## Overview

Declaring a NixOS or Home Manager module option with `lib.types.attrsOf lib.types.package` or nested `lib.types.attrsOf (lib.types.attrsOf ...)` forces strict type checking across **all** entries in the attribute set as soon as any single key is accessed.

## Why this is slow

In `nixpkgs/lib/types.nix`, `types.attrsOf` evaluates `merge` across every attribute value eagerly to handle conditional definitions (`mkIf`) and priority merging at the attrset level. For package sets (`types.attrsOf types.package`) or large nested attribute maps, evaluating one key forces hundreds of unused packages or subtrees to be instantiated and type-checked. `lib.types.lazyAttrsOf` defers evaluation of each attribute value until that key is actually forced.

**Evaluation impact:** Measured in `lib.evalModules` across n=5..500 entries (reading one key): **35%–60% less GC allocation** and **40%–76% fewer thunks**.

## Bad

```nix
options.extraPackages = lib.mkOption {
  type = lib.types.attrsOf lib.types.package;
  default = { };
};
```

## Good

```nix
options.extraPackages = lib.mkOption {
  type = lib.types.lazyAttrsOf lib.types.package;
  default = { };
};
```

## Caveats

`lib.types.lazyAttrsOf` does not support conditional top-level attribute removal via `mkIf false` on individual keys in the same way `attrsOf` does; verify module tests before switching if modules merge conditional keys into the option.

## Related

[PERF014](#perf014), [PERF015](#perf015)
