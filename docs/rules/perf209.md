# PERF209 — Trivial `builtins.toJSON` on constants or `builtins.typeOf` on container literals {#perf209}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF209` (`static-to-json-and-typeof-literal`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

Calling `builtins.toJSON` on trivial literals (`{ }`, `[ ]`, `true`, `false`, `null`, integers) invokes the C++ JSON serializer (`printValueAsJSON`), builds a temporary `std::ostringstream`, and allocates a fresh string value on every evaluation. Similarly, calling `builtins.typeOf` on a literal attrset `{ ... }` or list `[ ... ]` allocates the entire container in memory solely to inspect its tag and immediately discard it. In C++ Nix this drives avoidable Boehm GC allocations; in `iets`, the discarded container or serialized string remains resident in the worker bump arena until exit.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` across `n ∈ {50, 500, 2000}`: **-60.2% to -94.6% GC allocations** and **-98.0% to -100.0% thunks and lookups**. (Observed in real-world `nixpkgs` as `builtins.toJSON { }` with 100% precision.)

## Before (slow)

```nix
{
  emptyConfig = builtins.toJSON { };
  enabledJson = builtins.toJSON true;
  containerKind = builtins.typeOf { a = 1; b = 2; };
}
```

## After (fast)

```nix
{
  emptyConfig = "{}";
  enabledJson = "true";
  containerKind = "set";
}
```

## When to ignore / Edge cases

- **No semantic caveats for pure literals**: For empty `{ }`/`[ ]`, booleans, `null`, and integers, `builtins.toJSON` produces an exact deterministic string with no string context; for non-recursive plain attrset/list literals, `builtins.typeOf` does not force inner elements and always returns `"set"` or `"list"`.
- **Self-documenting config templates**: If a top-level file intentionally writes `builtins.toJSON { }` to show that a placeholder is JSON-encoded (not in a hot loop), the runtime overhead is tiny and can be silenced with `# nixperf: ignore[PERF209]`.
- **Unit tests**: Suppress in test suites exercising `builtins.toJSON` or `builtins.typeOf`.

## See also

[PERF215](#perf215), [PERF216](#perf216), [PERF217](#perf217), [RT023](#rt023)
