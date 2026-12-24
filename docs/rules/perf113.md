# PERF113: `mapAttrs'` over `filterAttrs` ignores keys and allocates two throwaway attrsets {#perf113}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF113` |
| **Slug** | `map-attrs-prime-of-filter-attrs-unused-key` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF113]` |

## Overview

Chaining `lib.mapAttrs' (_: v: body) (lib.filterAttrs (_: v: pred) s)` when neither lambda uses the attribute key allocates two full throwaway intermediate attrsets (`filterAttrs` via `removeAttrs`, then `mapAttrs'` via `mapAttrs` + `attrValues`) before feeding `builtins.listToAttrs`.

## Why this is slow

Multi-size pre-forced benchmarks (`n = 50..2000`) show filtering and mapping `builtins.attrValues s` directly reduces GC allocations by **34%–51%**, thunks by **50%–61%**, closure `Env` frames by **~63%**, and lookups by **~33%**.

## Bad

```nix
lib.mapAttrs' (_: v: { name = v.id; value = v; }) (lib.filterAttrs (_: v: v.enable) items)
```

## Good

```nix
builtins.listToAttrs (
  builtins.map (v: { name = v.id; value = v; }) (
    builtins.filter (v: v.enable) (builtins.attrValues items)
  )
)
```

## How to fix

Filter and map `builtins.attrValues s` directly and pass the result to `builtins.listToAttrs`. Run `nixperf lint -fix` to rewrite automatically.

## Related

[PERF056](#perf056), [PERF057](#perf057), [PERF033](#perf033)
