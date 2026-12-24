# PERF044: `lib.filesystem.listFilesRecursive` called on repository or parent root (`./.` or `../.`) {#perf044}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF044` |
| **Slug** | `root-list-files-recursive` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-Fixable** | No (manual refactor) |
| **Suppress** | `# nixperf: ignore[PERF044]` |

## Overview

Recursively traversing `./.` or `../.` during evaluation walks every subdirectory (including `.git`, `result`, `node_modules`, build artifacts) and invalidates eval cache on any file change.

## Why this is slow

`lib.filesystem.listFilesRecursive` calls `builtins.readDir` recursively on every directory it encounters. Starting at `./.` or `../.` stats and enumerates the entire repository tree during evaluation.

**Evaluation impact:** Heavy filesystem I/O, symbol/attr allocations, and constant evaluation-cache invalidation; related to [RT006](#rt006).

## Bad

```nix
lib.filesystem.listFilesRecursive ./. 
```

## Good

```nix
lib.filesystem.listFilesRecursive ./modules
```

## How to fix

Scope `listFilesRecursive` to a dedicated subdirectory (e.g. `./modules` or `./pkgs`), or use `lib.fileset` to declaratively select tracked source files.

## Caveats

If you intentionally auto-discover files across the repo root, suppress with `# nixperf: ignore[PERF044]`.

## Related

[PERF016](#perf016), [PERF020](#perf020), [RT006](#rt006)
