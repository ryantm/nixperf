# PERF139: `builtins.listToAttrs` on a static list of `{ name; value; }` literals instead of an attrset literal {#perf139}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF139` |
| **Slug** | `static-list-to-attrs-literal` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF139]` |

## Why it hurts

Passing a literal list of static `{ name = "k"; value = v; }` or `lib.nameValuePair "k" v` entries to `builtins.listToAttrs` forces the evaluator to do work at runtime that the Nix parser already does at parse time for an attribute set literal. At evaluation time, Nix allocates the outer list array, N intermediate 2-field attrsets (plus curried `nameValuePair` closures and `Env` frames if used), looks up `.name` and `.value` on each record, and sorts all N keys in O(N log N) time to construct the final attrset.

Writing `{ k1 = v1; k2 = v2; }` directly constructs the attrset straight from the AST's pre-sorted static bindings. In **C++ Nix**, this cuts **65%–85% of GC allocations**, **62% of thunks**, and **94%–99.9% of attribute lookups**. In **`iets`**, avoiding the throwaway list and N intermediate `{ name; value; }` records prevents permanent bump-arena waste.

## Before (slow)

```nix
builtins.listToAttrs [
  (lib.nameValuePair "a" 1)
  (lib.nameValuePair "b" 2)
]
```

## After (fast)

```nix
{
  a = 1;
  b = 2;
}
```

## When to ignore / Edge cases

- **Duplicate keys**: `builtins.listToAttrs [ { name = "a"; value = 1; } { name = "a"; value = 2; } ]` silently keeps the *first* entry (`{ a = 1; }`), whereas `{ a = 1; a = 2; }` is a Nix evaluation error (`attribute 'a' already defined`). `nixperf` verifies that all static keys are distinct before flagging or auto-fixing.
- **Dynamic keys or programmatic lists**: Lists containing dynamic `${...}` keys or generated elements cannot be written as static literals and are not flagged.
- **Non-identifier keys**: Keys containing hyphens, spaces, or special characters (like `"foo.bar"`) are automatically quoted (`"foo.bar" = v;`) by `nixperf lint -fix`.
- Suppress specific cases with `# nixperf: ignore[PERF139]`.

## See also

[PERF057](#perf057), [PERF117](#perf117), [PERF129](#perf129)
