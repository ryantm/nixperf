# PERF126: `lib.boolToString` wraps a trivial `if` expression in a pure-Nix function call {#perf126}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF126` |
| **Slug** | `lib-bool-to-string-over-if` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF126]` |

## Why it hurts

`lib.boolToString` is a one-line pure-Nix helper (`b: if b then "true" else "false"`). Because Nix does not inline pure-Nix functions, every call must look up `boolToString` on `lib`, allocate an `Env` frame binding `b`, enter the closure, and evaluate the `if` expression. Across `nixpkgs`, this pattern appears hundreds of times (249 hits in the full-tree audit), often inside NixOS module config generators and list traversals.

In **C++ Nix**, inlining the `if` eliminates **up to 29% of GC allocations** and **50% of `Env` frames and function calls** around the conversion. In **`iets`**, avoiding the closure dispatch and argument thunk keeps worker arena footprints smaller and reduces thunk-graph edges when evaluating large module sets in parallel.

## Before (slow)

```nix
lib.boolToString cfg.enable
```

## After (fast)

```nix
if cfg.enable then "true" else "false"
```

## When to ignore / Edge cases

- **Higher-order usage**: Passing `lib.boolToString` as a first-class function value (e.g., `builtins.map lib.boolToString flags`) is not flagged; only saturated calls `lib.boolToString expr` are rewritten.
- **Readability in cold paths**: This rule is `info` severity. Outside hot loops or heavily-evaluated modules, the savings per call site are small; if you prefer `lib.boolToString` for stylistic clarity in cold configuration files, you can ignore `PERF126` or suppress individual lines with `# nixperf: ignore[PERF126]`.
- **Operator precedence**: When embedded as a function argument or inside a list, wrap the `if` expression in parentheses (`(if cfg.enable then "true" else "false")`), which `nixperf lint -fix` handles automatically.

## See also

[PERF068](#perf068), [PERF120](#perf120), [PERF127](#perf127)
