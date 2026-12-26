# PERF113 — `mapAttrs'` over `filterAttrs` ignores keys and allocates two throwaway attrsets {#perf113}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF113` (`map-attrs-prime-of-filter-attrs-unused-key`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF113]` |

## Why it hurts

`lib.mapAttrs' (_: v: body) (lib.filterAttrs (_: v: pred) s)` builds **two** completely throwaway intermediate attribute sets before producing its final result: `lib.filterAttrs` allocates a key list, runs pure-Nix filtering, and calls `builtins.removeAttrs` to build a filtered attrset; then `lib.mapAttrs'` calls `builtins.mapAttrs` to build a second attrset of `{ name; value; }` records, extracts `attrValues`, and re-sorts them in `builtins.listToAttrs`.

Because neither predicate nor mapper uses the input keys, operating directly on `builtins.attrValues s` with native `builtins.filter`, `builtins.map`, and `builtins.listToAttrs` eliminates both throwaway attrsets—cutting GC allocations by 34%–51%, thunks by 50%–61%, and closure `Env` frames/calls by ~63% in C++ Nix. In `iets`, the memory savings are amplified because dead intermediate attrsets are never reclaimed from bump-allocated worker arenas.

## Before (slow)

```nix
lib.mapAttrs'
  (_: v: { name = v.id; value = v; })
  (lib.filterAttrs (_: v: v.enable) services)
```

## After (fast)

```nix
builtins.listToAttrs (
  builtins.map
    (v: { name = v.id; value = v; })
    (builtins.filter (v: v.enable) (builtins.attrValues services))
)
```

## When to ignore / Edge cases

- **Duplicate output keys**: Both `lib.mapAttrs'` and `builtins.listToAttrs` follow Nix's first-wins rule in sorted input-key order (`attrValues` returns values in sorted key order), so semantics are identical even if two items emit the same `name`.
- **Input keys actually used**: If either callback references the input attribute name, `PERF113` does not apply.
- Suppress with `# nixperf: ignore[PERF113]`.

## See also

[PERF033](#perf033), [PERF034](#perf034), [PERF056](#perf056), [PERF057](#perf057), [RT009](#rt009), [RT031](#rt031)
