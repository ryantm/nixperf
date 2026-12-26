# PERF021: Constant-path I/O or import inside lambda body {#perf021}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF021` |
| **Slug** | `loop-invariant-io-in-lambda` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | No (manual refactor) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF021]` |

## Why it hurts

Nix does not perform loop-invariant code motion (LICM) or common subexpression hoisting out of lambdas. Placing `builtins.readFile`, `builtins.fromJSON`, `builtins.fromTOML`, `builtins.readDir`, or a zero-arg/constant `import` inside a function body re-executes it on every single call:

- **C++ Nix**: Re-reads the file from disk (or store) and re-parses the entire JSON/TOML AST on every invocation, multiplying I/O syscalls, string allocations, and Boehm GC pressure ([RT006](#rt006)).
- **`iets`**: Every redundant parse allocates a fresh copy of the entire decoded attrset/list tree permanently inside worker bump arenas, inflating RSS proportionally to call count.

## Before (slow)

```nix
# Reads and parses data.json from scratch for every key in `keys`
builtins.map (k: (builtins.fromJSON (builtins.readFile ./data.json)).${k}) keys
```

## After (fast)

```nix
# Read and parse once outside the lambda; Nix memoizes the `let` thunk
let
  data = builtins.fromJSON (builtins.readFile ./data.json);
in
builtins.map (k: data.${k}) keys
```

## When to ignore / Edge cases

- **Parameterized `import ./helper.nix { ... loopVar ... }`**: Nix's `fileEvalCache` *does* memoize `import ./helper.nix` itself (returning the cached lambda), so calling `(import ./helper.nix) { inherit x; }` does not re-parse the `.nix` file — only the function body runs per `x` (unless that body itself does unhoisted I/O; see [PERF241](#perf241)).
- **Deferred error / rare invocation**: Hoisting into an outer `let` is still lazy in Nix (the thunk is only forced if the lambda is called at least once and references `data`), so hoisting is almost always strictly better. Suppress deliberate edge cases with `# nixperf: ignore[PERF021]`.

## See also

[RT005](#rt005), [RT006](#rt006), [PERF014](#perf014), [PERF020](#perf020), [PERF241](#perf241)
