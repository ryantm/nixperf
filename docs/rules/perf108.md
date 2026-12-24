# PERF108: `builtins.scopedImport` bypasses `fileEvalCache` and leaks parsed AST nodes {#perf108}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF108` |
| **Slug** | `scoped-import-uncached` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF108]` |

## Overview

Unlike regular `import`, `builtins.scopedImport` (`src/libexpr/primops.cc:prim_scopedImport`) bypasses both `EvalState::fileEvalCache` and `importResolutionCache`, and calls `parse()` directly on every invocation.

## Why this is slow

Because Nix bump-allocates parsed AST nodes into `mem.exprs` (which is never garbage-collected), calling `builtins.scopedImport` repeatedly re-reads the file from disk, re-parses it from scratch, and permanently leaks a full copy of its AST in evaluator memory on every call.

## Bad

```nix
builtins.map (scope: builtins.scopedImport scope ./template.nix) scopes
```

## Good

```nix
let
  template = import ./template.nix; # parsed and cached once; returns `scope: ...`
in
builtins.map template scopes
```

## How to fix

Refactor the imported file to take its arguments explicitly as a Nix function (`{ a, b, ... }: ...`) and call `import ./file.nix` so Nix parses and caches it once in `fileEvalCache`.

## Related

[PERF014](#perf014), [PERF021](#perf021), [PERF079](#perf079)
