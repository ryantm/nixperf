# PERF122: Legacy `sourceByRegex`/`sourceByGlobs`/`sourceFilesBySuffices` or stacked `filterSource` {#perf122}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF122` |
| **Slug** | `legacy-regex-source-filter` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF122]` |

## Overview

Legacy Nixpkgs source filters (`lib.sourceByRegex`, `lib.sourceByGlobs`, `lib.sourceFilesBySuffices`) and stacked `builtins.filterSource` / `lib.cleanSourceWith` calls evaluate pure-Nix filter closures on every entry in the directory tree during evaluation.

## Why this is slow

- `lib.sourceByRegex` calls unhoisted `match re relPath` inside `any`, recompiling regexes per file × pattern.
- `lib.sourceByGlobs` re-splits the file path via `builtins.split "/"` inside every pattern matcher for every file.
- `lib.sourceFilesBySuffices` unconditionally returns `true` for all directories, descending into `.git`, `node_modules`, and build directories.
- Stacked `builtins.filterSource` walks and copies the tree to `/nix/store` multiple times.

## Bad

```nix
lib.sourceByRegex ./. [ "^src(/.*)?$" "^Cargo\\.(toml|lock)$" ]
```

## Good

```nix
lib.fileset.toSource {
  root = ./.;
  fileset = lib.fileset.unions [ ./src ./Cargo.toml ./Cargo.lock ];
}
```

## How to fix

Migrate to `lib.fileset.toSource` (declarative, single-pass, excludes untracked/build trees cleanly, and evaluates lazily without per-file regex churn).

## Related

[PERF016](#perf016), [PERF020](#perf020), [PERF044](#perf044)
