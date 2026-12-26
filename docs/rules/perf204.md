# PERF204 — Static `lib.escapeRegex` or `lib.escapeXML` on constant string literals {#perf204}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF204` |
| **Slug** | `static-escape-regex-xml` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF204]` |

## Why it hurts

In Nixpkgs, `lib.escapeRegex` and `lib.escapeXML` are pure-Nix helpers implemented via `builtins.replaceStrings` over multi-element character lookup tables (13 regex metacharacters for `escapeRegex`, 5 XML entities for `escapeXML`). Calling them on a constant string literal executes those replacement tables and allocates intermediate strings and thunks on every evaluation for an output that never changes.

- **C++ Nix**: Replacing the call with the pre-escaped constant string literal eliminates the pure-Nix wrapper, replacement-table lookups, and intermediate string buffers, cutting **70%–97% of GC allocations**, **99.8% of thunks**, and **98%–100% of lookups**.
- **`iets`**: Removes dead character-replacement buffers and helper thunks from bump-allocated worker arenas.

## Before (slow)

```nix
{
  pattern = lib.escapeRegex "foo.bar[0]";
  label = lib.escapeXML "a < b & c";
}
```

## After (fast)

```nix
{
  pattern = "foo\\.bar\\[0]";
  label = "a &lt; b &amp; c";
}
```

## When to ignore / Edge cases

- **Readability of heavily escaped literals**: On complex regex or XML snippets evaluated only once at top level, writing `lib.escapeRegex "a.b[0]+(c)"` can be easier for humans to verify than double-escaped Nix backslashes (`"a\\.b\\[0]\\+\\(c\\)"`). Keep it readable in cold paths and suppress with `# nixperf: ignore[PERF204]`, but always fold or hoist calls inside loops (see [PERF165](#perf165)).
- **Dynamic strings**: Calls with non-constant expressions (e.g., `lib.escapeXML cfg.title`) are never flagged.

## See also

[PERF165](#perf165), [PERF173](#perf173), [PERF182](#perf182), [PERF189](#perf189), [RT011](#rt011)
