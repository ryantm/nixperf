# PERF029: `map (k: s.${k}) (attrNames s)` allocates keys and looks up every attribute instead of `builtins.attrValues` {#perf029}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF029` |
| **Slug** | `redundant-map-attr-names-get-attr` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF029]` |

## Why it hurts

Mapping `k: s.${k}` (or `k: builtins.getAttr k s`) over `builtins.attrNames s` extracts every key string into an intermediate list, allocates `n` closure thunks, and then performs `n` separate `O(log n)` binary searches back into `s` to recover the values that were already sitting next to those keys:

- **C++ Nix**: Pays `O(n log n)` lookups plus an `O(n)` key-list allocation and `n` `map` thunks, whereas `builtins.attrValues s` copies the value pointers straight out of `s`'s sorted binding array in a single `O(n)` C++ loop.
- **`iets`**: The throwaway `attrNames` key list and `n` `getAttr` thunks permanently occupy bump-allocated worker arenas without mid-eval GC ([RT031](#rt031)).

## Before (slow)

```nix
# Allocates all keys, then performs N O(log n) lookups back into `s`
builtins.map (k: s.${k}) (builtins.attrNames s)

builtins.map (k: builtins.getAttr k s) (builtins.attrNames s)
```

## After (fast)

```nix
# Single-pass O(n) native extraction in exact lexicographical key order
builtins.attrValues s
```

## When to ignore / Edge cases

- **Semantic equivalence**: Both `builtins.attrNames` and `builtins.attrValues` iterate bindings in the exact same lexicographical key order, and `builtins.attrValues` preserves exact value laziness (none of the attribute values are forced until read from the returned list).
- **Transformed values**: If the lambda also uses `k` directly (e.g., `k: "${k}=${s.${k}}"`), this rule does not fire — use `lib.mapAttrsToList` instead. Suppress unusual cases with `# nixperf: ignore[PERF029]`.

## See also

[RT031](#rt031), [PERF010](#perf010), [PERF030](#perf030), [PERF035](#perf035)
