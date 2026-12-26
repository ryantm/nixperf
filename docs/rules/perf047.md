# PERF047 — `lib.concatMapAttrsStringSep` ignores the attribute key and allocates a throwaway attrset {#perf047}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF047` (`concat-map-attrs-string-sep-unused-key`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` (C++ Nix & `iets`) |
| **Suppress** | `# nixperf: ignore[PERF047]` |

## Why it hurts

`lib.concatMapAttrsStringSep sep f set` is defined in `nixpkgs/lib` as `builtins.concatStringsSep sep (builtins.attrValues (builtins.mapAttrs f set))`. When `f` ignores the key parameter, `builtins.mapAttrs` still constructs a full intermediate attribute set solely to discard all its keys on the very next call.

- **C++ Nix:** `builtins.mapAttrs` allocates a new `Bindings` array duplicating every key symbol and creates a 2-argument curried thunk per binding before `builtins.attrValues` copies the values out into a list. Mapping directly over `builtins.attrValues set` skips the entire intermediate attrset and halves closure arity.
- **`iets`:** Because bump-allocated worker arenas do not free dead intermediates during evaluation, the throwaway mapped attrset and its per-key thunks permanently consume arena memory.

Measured across `n = 5..2000`: **12%–76% fewer GC allocations** and **up to 85% fewer thunks**. Appears 4 times in `nixpkgs` with 100% precision.

## Before (slow)

```nix
lib.concatMapAttrsStringSep "\n" (_: grammar: grammar.text) grammars
```

## After (fast)

```nix
builtins.concatStringsSep "\n" (builtins.map (grammar: grammar.text) (builtins.attrValues grammars))
```

## When to ignore / Edge cases

- **Identity value projection:** When the callback is `(_: v: v)`, you can drop `builtins.map` altogether and write `builtins.concatStringsSep sep (builtins.attrValues s)` (which `nixperf lint -fix` emits automatically).
- **Order preservation:** Both `builtins.mapAttrs` + `builtins.attrValues` and `builtins.attrValues` alone iterate in sorted key order, so the joined string is bit-for-bit identical.
- If the attribute key is actually needed, use `concatMapAttrsStringSep` (or if the *value* is unused, see [PERF097](#perf097)). Suppress exceptions with `# nixperf: ignore[PERF047]`.

## See also

[PERF030](#perf030), [PERF049](#perf049), [PERF097](#perf097), [RT023](#rt023), [RT031](#rt031)
