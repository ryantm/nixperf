# PERF188 — `builtins.concatLists` on nested literal lists {#perf188}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF188` |
| **Slug** | `concat-lists-of-literal-lists` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF188]` |

## Why it hurts

Passing a literal list whose elements are all literal lists — such as `builtins.concatLists [ [ a b ] [ c d ] ]` — allocates the outer list array, allocates each inner list array plus thunks for its elements, invokes `builtins.concatLists`, and copies all `Value*` pointers into yet another freshly allocated flat array.

- **C++ Nix**: Writing the flat list literal `[ a b c d ]` directly allocates a single list array with zero intermediate lists or primop calls, eliminating **up to 45% of GC allocations** and **99.3%–100% of thunks and lookups** when evaluated inside a loop or repeated function call.
- **`iets`**: Avoids permanently retaining the dead outer and inner literal list arrays in worker bump arenas.

## Before (slow)

```nix
builtins.concatLists [
  [ "foo" "bar" ]
  [ "baz" "qux" ]
]
```

## After (fast)

```nix
[ "foo" "bar" "baz" "qux" ]
```

## When to ignore / Edge cases

- **Mixed dynamic/literal lists**: `builtins.concatLists [ [ a b ] dynamicList [ c d ] ]` is genuinely useful (and often faster than chained `++`, see [PERF038](#perf038)); `PERF188` only fires when *every* element of the outer literal list is itself a literal list.
- **Visual grouping in cold top-level definitions**: If nested lists are used solely for visual grouping in a single top-level configuration list (evaluated once), comments inside a flat list are cleaner and faster; otherwise suppress with `# nixperf: ignore[PERF188]`.

## See also

[PERF038](#perf038), [PERF156](#perf156), [PERF172](#perf172), [PERF201](#perf201), [RT002](#rt002)
