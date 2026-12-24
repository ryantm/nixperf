# PERF045: `attrByPath`/`hasAttrByPath`/`getAttrFromPath`/`setAttrByPath` with a static literal path {#perf045}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF045` |
| **Slug** | `static-attr-path-helper` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF045]` |

## Overview

Passing a constant list of static string literals (e.g., `[ "services" "foo" "enable" ]`) to `lib.attrByPath`, `lib.hasAttrByPath`, `lib.getAttrFromPath`, or `lib.setAttrByPath` runs recursive pure-Nix list traversal where Nix's native attribute syntax suffices.

## Why this is slow

Each `lib.*ByPath` helper is implemented as a recursive pure-Nix function that checks list emptiness, slices via `head`/`tail` (or index stepping), checks `isAttrs`, and dispatches `builtins.hasAttr`/`builtins.getAttr` on every path segment. Native attribute selection (`s.a.b or default`), existence testing (`s ? a.b`), lookup (`s.a.b`), and nested attrset literals (`{ a.b = v; }`) execute directly inside a single C++ evaluator AST node with zero intermediate thunks.

**Evaluation impact:** Measured across n=5..500: **76%–98% less GC allocation** and **97%–99.9% fewer thunks** for `attrByPath`/`hasAttrByPath`/`getAttrFromPath` (**44%–82% less GC allocation** and **75%–90% fewer thunks** for `setAttrByPath`).

## Bad

```nix
lib.attrByPath [ "services" "foo" "enable" ] false config
lib.hasAttrByPath [ "environment" "darwinConfig" ] options
lib.getAttrFromPath [ "services" "pgbouncer" "enable" ] config
lib.setAttrByPath [ "services" "foo" "port" ] 8080
```

## Good

```nix
config.services.foo.enable or false
options ? environment.darwinConfig
config.services.pgbouncer.enable
{ services.foo.port = 8080; }
```

## How to fix

Replace static-path calls with native Nix syntax:

- `lib.attrByPath [ "a" "b" ] default s` → `s.a.b or default`
- `lib.hasAttrByPath [ "a" "b" ] s` → `s ? a.b`
- `lib.getAttrFromPath [ "a" "b" ] s` → `s.a.b`
- `lib.setAttrByPath [ "a" "b" ] v` → `{ a.b = v; }`

Safe deterministic rewrite via `nixperf lint -fix` (automatically quotes segments containing dots, spaces, special characters, or Nix keywords, and parenthesizes targets/defaults where precedence requires it).

## Caveats

Both `lib.attrByPath` / `s.a.b or default` and `lib.hasAttrByPath` / `s ? a.b` handle non-attrset intermediate or root values (such as `null`) identically by returning the default / `false`. Dynamic paths (variables or interpolated strings) are unaffected by this rule.

## Related

[PERF009](#perf009), [PERF029](#perf029)
