# PERF122 — Legacy `sourceByRegex`/`sourceByGlobs`/`sourceFilesBySuffices` or stacked `filterSource` {#perf122}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF122` (`legacy-regex-source-filter`) |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF122]` |

## Why it hurts

`lib.sourceByRegex`, `lib.sourceByGlobs`, and `lib.sourceFilesBySuffices` wrap `builtins.filterSource` with a pure-Nix callback invoked for **every single file and directory** in the source tree. On every entry, Nix evaluates pure-Nix regex/glob matchers across all patterns (re-invoking `builtins.match` O(files * patterns) times) and often descends into giant ignored directories like `.git`, `target`, or `node_modules` unless pruned explicitly. Worse, stacking two `builtins.filterSource` calls walks and copies the tree into `/nix/store` **multiple times**—producing dead intermediate store paths and wasting NAR hashing I/O in both C++ Nix and `iets` ([RT029](#rt029)).

`lib.fileset.toSource` builds a declarative fileset algebra over tracked/selected paths in a single pass with zero per-file regex churn, only touching directories referenced by the fileset, and copying the minimal store tree once.

## Before (slow)

```nix
src = lib.sourceByRegex ./. [
  "^src(/.*)?$"
  "^Cargo\\.toml$"
  "^Cargo\\.lock$"
];
```

## After (fast)

```nix
src = lib.fileset.toSource {
  root = ./.;
  fileset = lib.fileset.unions [
    ./src
    ./Cargo.toml
    ./Cargo.lock
  ];
};
```

## When to ignore / Edge cases

- **Missing optional paths**: `lib.fileset.unions [ ./src ./optional ]` throws at evaluation time if `./optional` does not exist; use `lib.fileset.maybeMissing ./optional` for optional paths.
- **Filter predicates based on file extensions across deep trees**: Use `lib.fileset.fileFilter (file: file.hasExt "rs" || file.name == "Cargo.toml") ./.` composed via `lib.fileset.intersection` / `lib.fileset.difference`—it evaluates cleanly in one pass without regexes.
- **Legacy Nixpkgs (< 23.11)**: `lib.fileset` was introduced in Nixpkgs 23.11; older pins can use a single `lib.cleanSourceWith` with a fast `lib.hasSuffix` predicate. Suppress with `# nixperf: ignore[PERF122]`.

## See also

[PERF016](#perf016), [PERF020](#perf020), [PERF044](#perf044), [RT006](#rt006), [RT024](#rt024), [RT029](#rt029)
