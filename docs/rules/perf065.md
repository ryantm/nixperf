# PERF065 — Same static path read multiple times via `readFile`/`readDir`/`importJSON`/`importTOML` in one file {#perf065}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF065` (`repeated-static-read-file`) |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF065]` |

## Why it hurts

Unlike `import ./file.nix` (which Nix memoizes in `fileEvalCache`), separate calls to `builtins.readFile`, `builtins.readDir`, `lib.importJSON`, or `lib.importTOML` on the exact same static path are **not** deduplicated by the evaluator.

- **C++ Nix:** Each AST call site opens and reads the file from disk (or stats the directory), allocates a brand-new string or parsed JSON/TOML attrset tree on the Boehm GC heap, and re-interns keys. Hoisting the read once into a `let` binding shares a single evaluated `Value*` pointer across all references.
- **`iets`:** Each duplicate call performs blocking filesystem I/O and writes another permanent copy of the file contents or parsed JSON/TOML structure into bump-allocated worker arenas with no mid-eval reclamation.

Appears **8 times** across `nixpkgs` with 100% precision.

## Before (slow)

```nix
{
  version = (lib.importJSON ./package.json).version;
  deps = (lib.importJSON ./package.json).dependencies;
}
```

## After (fast)

```nix
let
  pkgJson = lib.importJSON ./package.json;
in
{
  version = pkgJson.version;
  deps = pkgJson.dependencies;
}
```

## When to ignore / Edge cases

- **Mutually exclusive lazy branches:** If two `builtins.readFile ./foo` calls live in mutually exclusive branches (e.g., `if cond then ... else ...` or independent top-level outputs that are never evaluated together), only one runs per evaluation — hoisting into a shared `let` is still lazy (a Nix `let` binding is only forced if referenced!) and keeps the code DRY with zero downside.
- **Escaping closure caveat (C++ Nix):** Avoid hoisting a huge `importJSON` binding into the *same* `let` block as an unrelated long-lived escaping lambda that does not use it (see [PERF235](#perf235)); scope the `let` tightly around its consumers.
- Suppress exceptions with `# nixperf: ignore[PERF065]`.

## See also

[PERF020](#perf020), [PERF021](#perf021), [PERF235](#perf235), [PERF241](#perf241), [RT006](#rt006)
