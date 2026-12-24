# PERF093: Git fetcher enables `leaveDotGit = true` or `fetchSubmodules = true` {#perf093}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF093` |
| **Slug** | `fetch-unnecessary-dotgit-or-submodules` |
| **Severity** | `info` |
| **Category** | `build` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF093]` |

## Overview

Setting `leaveDotGit = true` or `fetchSubmodules = true` on `fetchFromGitHub`, `fetchFromGitLab`, `fetchgit`, or `builtins.fetchGit` significantly increases fetch time, disk usage, and store-path size.

## Why this is slow

- `leaveDotGit = true` copies the `.git` object database into `/nix/store`, bloats the source derivation, and makes fixed-output derivation (FOD) hashes fragile across git version updates.
- `fetchSubmodules = true` forces recursive network clones and hashing of every submodule tree even when submodules are unused (e.g., docs/tests/examples).

## Bad

```nix
fetchFromGitHub {
  owner = "example";
  repo = "tool";
  rev = "v1.2.3";
  leaveDotGit = true;
  hash = "sha256-...";
}
```

## Good

```nix
fetchFromGitHub {
  owner = "example";
  repo = "tool";
  rev = "v1.2.3";
  hash = "sha256-...";
}
```

## How to fix

Remove `leaveDotGit = true` (pass version strings or commit metadata explicitly to the build instead) and disable `fetchSubmodules` unless the build strictly requires submodule sources.

## Related

[PERF016](#perf016), [PERF077](#perf077)
