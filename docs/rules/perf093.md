# PERF093 — Git fetcher enables `leaveDotGit = true` or `fetchSubmodules = true` {#perf093}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF093` (`fetch-unnecessary-dotgit-or-submodules`) |
| **Severity** | `info` |
| **Category** | `build` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF093]` |

## Why it hurts

Setting `leaveDotGit = true` on `fetchFromGitHub`, `fetchFromGitLab`, `fetchgit`, or `builtins.fetchGit` retains the `.git` object database inside the fixed-output derivation (FOD) store path. Beyond bloating `/nix/store` and slowing down NAR hashing during both build-time fetches and eval-time `builtins.fetchGit` (in C++ Nix and `iets`), `.git` directory layout is not guaranteed byte-for-byte identical across Git releases, causing brittle FOD hash mismatches.

Setting `fetchSubmodules = true` forces recursive cloning and hashing of every submodule tree even when build dependencies could be supplied from Nixpkgs—multiplying network latency, disk usage, and store NAR size.

## Before (slow)

```nix
pkgs.fetchFromGitHub {
  owner = "org";
  repo = "project";
  rev = "v1.2.3";
  leaveDotGit = true;
  fetchSubmodules = true;
  hash = "sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=";
}
```

## After (fast)

```nix
pkgs.fetchFromGitHub {
  owner = "org";
  repo = "project";
  rev = "v1.2.3";
  hash = "sha256-BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=";
}
```

## When to ignore / Edge cases

- **Required upstream submodules**: Many C/C++/Rust repositories genuinely depend on vendored git submodules to compile (~91% of `PERF093` hits in Nixpkgs are legitimate `fetchSubmodules = true`). Only remove `fetchSubmodules = true` if the submodules are unused (e.g. docs/tests) or already packaged in Nixpkgs.
- **`leaveDotGit = true` with `postFetch` stripping**: If a build strictly needs `git rev-list` / `git describe` metadata at fetch time, extract it into a static file in `postFetch` and `rm -rf $out/.git` so `.git` never enters the final NAR hash.
- Suppress legitimate uses with `# nixperf: ignore[PERF093]`.

## See also

[PERF016](#perf016), [PERF077](#perf077), [PERF100](#perf100), [RT017](#rt017)
