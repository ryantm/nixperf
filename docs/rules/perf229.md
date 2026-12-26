# PERF229 — Repeated `fromJSON`/`fromTOML`/`importJSON`/`importTOML` on the same input in one file {#perf229}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF229` (`repeated-pure-parse-call-in-file`) |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | No (advisory) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

While Nix memoizes `import ./foo.nix` by file path, it does **not** memoize `builtins.fromJSON`, `builtins.fromTOML`, `lib.importJSON`, or `lib.importTOML` across separate call sites. Calling `(builtins.fromJSON raw).a` and `(builtins.fromJSON raw).b` in the same file invokes the C++ JSON/TOML parser twice, allocates two completely independent Nix attrset/list trees, and (for `importJSON`/`importTOML`) reads the file from disk multiple times.

- **C++ Nix**: Adds **28%+ extra GC allocations** (scaling linearly with duplicate call count), redundant disk I/O, and duplicate `SymbolTable` lookups.
- **`iets`**: Each duplicate parse allocates another full copy of the parsed AST in the bump-allocated arena with no mid-eval reclamation, multiplying peak RSS.

## Before (slow)

```nix
{
  name = (builtins.fromJSON rawJson).name;
  version = (builtins.fromJSON rawJson).version;
  deps = (builtins.fromJSON rawJson).dependencies;
}
```

## After (fast)

```nix
let
  parsed = builtins.fromJSON rawJson;
in
{
  inherit (parsed) name version;
  deps = parsed.dependencies;
}
```

## When to ignore / Edge cases

- **Separate lexical scopes with identically named parameters**: Two distinct lambdas (e.g., two separate `mkChangedOptionModule` callbacks that both bind a parameter named `value:`) operate on completely different runtime values and cannot share a single `let` binding. If a diagnostic ever triggers across unrelated scopes, suppress with `# nixperf: ignore[PERF229]`.
- **Mutually exclusive branches**: If two identical parse calls occur in disjoint `if`/`else` branches where at most one executes per evaluation, there is no runtime duplication—though hoisting to a shared `let` still cleans up the code.

## See also

[PERF021](#perf021), [PERF065](#perf065), [PERF230](#perf230), [PERF241](#perf241), [RT006](#rt006)
