# PERF010: Rebuilding an attrset via `listToAttrs (map ... (attrNames s))` instead of `builtins.mapAttrs` {#perf010}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF010` |
| **Slug** | `map-attrs-via-list-to-attrs` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF010]` |

## Why it hurts

Mapping over `builtins.attrNames s` into `{ name = k; value = ...; }` records and reassembling them with `builtins.listToAttrs` throws away the fact that `s`'s bindings are already sorted and unique:

- **C++ Nix**: Allocates (1) an `n`-element `attrNames` key list, (2) an `n`-element `map` list, (3) `n` temporary 2-binding `{ name; value; }` attrsets, performs `n` `O(log n)` lookups (`s.${k}`), and re-sorts all `n` entries in `O(n log n)` inside `listToAttrs` — roughly 3x–5x the allocations of native `O(n)` `builtins.mapAttrs`.
- **`iets`**: All `n` throwaway `{ name; value; }` attrsets and both intermediate lists stay pinned in bump-allocated arenas without mid-eval GC, inflating permanent RSS ([RT031](#rt031)).

## Before (slow)

```nix
# Allocates attrNames + map list + N { name; value; } sets + O(n log n) re-sort
builtins.listToAttrs (
  builtins.map (k: {
    name = k;
    value = transform set.${k};
  }) (builtins.attrNames set)
)
```

## After (fast)

```nix
# Single-pass O(n) native primop preserving sorted bindings directly
builtins.mapAttrs (_k: v: transform v) set
```

## When to ignore / Edge cases

- **Renamed or filtered keys**: `builtins.mapAttrs` preserves the exact key set of `set`. If the `name` field transforms `k` (e.g., `name = "prefix-${k}";`) or drops/duplicates keys, `builtins.listToAttrs` or `lib.mapAttrs'` is genuinely required.
- **Lazy value semantics**: Both forms produce lazy attribute values; `builtins.mapAttrs` passes `v` directly without repeating the `set.${k}` lookup. Suppress exceptional cases with `# nixperf: ignore[PERF010]`.

## See also

[RT014](#rt014), [RT031](#rt031), [PERF029](#perf029), [PERF030](#perf030), [PERF034](#perf034), [PERF035](#perf035)
