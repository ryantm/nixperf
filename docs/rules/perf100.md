# PERF100: `builtins.fetchGit` with a remote URL and no `shallow = true;` clones full Git history during evaluation {#perf100}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF100` |
| **Slug** | `non-shallow-fetchgit` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF100]` |

## Overview

Calling `builtins.fetchGit { url = "https://..."; rev = "..."; }` with a remote repository URL without setting `shallow = true;` clones the **entire Git commit history** synchronously during Nix evaluation.

## Why this is slow

For medium or large repositories, a full non-shallow clone during evaluation downloads hundreds of megabytes of packfiles, blocks evaluation for tens of seconds, and wastes local Git cache storage when only a single tree revision is needed.

## Bad

```nix
builtins.fetchGit {
  url = "https://github.com/org/repo.git";
  rev = "0123456789abcdef0123456789abcdef01234567";
}
```

## Good

```nix
builtins.fetchGit {
  url = "https://github.com/org/repo.git";
  rev = "0123456789abcdef0123456789abcdef01234567";
  shallow = true;
}
```

## How to fix

Add `shallow = true;` unless the build requires full Git history (such as `git describe` over tags), or move the dependency into `flake.nix` inputs.

## Related

[PERF077](#perf077), [PERF093](#perf093)
