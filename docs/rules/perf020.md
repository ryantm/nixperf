# PERF020: `builtins.readDir` called on repository or parent root (`./.` or `../.`) {#perf020}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF020` |
| **Slug** | `root-read-dir` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-Fixable** | No (manual refactor) |
| **Suppress** | `# nixperf: ignore[PERF020]` |

## Overview

Calling `builtins.readDir` on `./.` or `../.` enumerates every top-level entry and invalidates evaluation cache whenever unrelated root files change.

## Why this is slow

Scanning the repository root stats every top-level file/directory (including build outputs, lockfiles, and docs) and makes the evaluation depend on the root directory listing.

**Evaluation impact:** Filesystem stat overhead, extra symbol/attr allocations, and frequent eval-cache misses; related to [RT006](#rt006).

## Bad

```nix
builtins.readDir ./. 
```

## Good

```nix
builtins.readDir ./modules
```

## How to fix

Scope `builtins.readDir` to a dedicated subdirectory (such as `./modules`, `./hosts`, or `./pkgs`).

## Caveats

If your repository legitimately auto-discovers top-level files, suppress with `# nixperf: ignore[PERF020]`.

## Related

[PERF016](#perf016), [PERF021](#perf021), [RT006](#rt006)
