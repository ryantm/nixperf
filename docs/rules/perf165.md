# PERF165 — Static `lib.hasInfix` inside a traversal loop {#perf165}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF165` |
| **Slug** | `lib-has-infix-static-in-loop` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF165]` |

## Why it hurts

In Nixpkgs, `lib.hasInfix infix content` is implemented in pure Nix as `builtins.match ".*${lib.escapeRegex infix}.*" "${content}" != null`. When called with a static ASCII needle inside a traversal loop (`map`, `filter`, `foldl'`, `mapAttrs`, etc.), every single iteration re-runs `lib.escapeRegex` (a pure-Nix `builtins.replaceStrings` pass over regex metacharacters), allocates curried closures and `Env` frames, and interpolates the regex pattern string before invoking `builtins.match`.

- **C++ Nix**: Re-escaping and re-allocating the pattern string per element drives unnecessary Boehm GC churn and pure-Nix function call overhead (**62%–96% extra GC allocations**, **70%–93% more thunks**, **75%–78% more `Env` frames**, and **67%–70% more Nix function calls**).
- **`iets`**: Every discarded `escapeRegex` intermediate string and closure frame stays permanently in the worker's bump-allocated arena for the lifetime of the evaluation, adding both thunk-graph work and permanent RSS.

In Nixpkgs, this pattern appears across 17 loop sites, typically inside package/option name filters.

## Before (slow)

```nix
builtins.map (s: if lib.hasInfix "pool" s then "pool" else "server") hosts
```

## After (fast)

```nix
builtins.map (s: if builtins.match ".*pool.*" "${s}" != null then "pool" else "server") hosts
```

## When to ignore / Edge cases

- **Eta-reduced predicates**: `builtins.filter (lib.hasInfix "pool") xs` already partially applies `escapeRegex` once outside the loop (and `x: lib.hasInfix "pool" x` is handled by [PERF094](#perf094) eta-reduction).
- **Special characters / multiline strings**: `builtins.match` anchors the entire string and `.` matches newlines in Nix's POSIX ERE engine, matching `lib.hasInfix` semantics; keep `lib.hasInfix` if the needle contains complex escapes or is readability-critical in a cold path.
- **Small lists**: On tiny lists (< 10 elements) evaluated once, the difference is negligible. Silence with `# nixperf: ignore[PERF165]`.

## See also

[PERF094](#perf094), [PERF159](#perf159), [PERF164](#perf164), [PERF189](#perf189), [RT011](#rt011), [RT016](#rt016)
