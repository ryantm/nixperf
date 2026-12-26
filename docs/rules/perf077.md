# PERF077 — `builtins.fetchTarball` without a `sha256`/`hash` re-downloads on TTL expiry during evaluation {#perf077}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF077` (`unpinned-fetch-tarball`) |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF077]` |

## Why it hurts

Calling `builtins.fetchTarball` with a plain URL string or an attrset missing `sha256` (or `hash`) turns Nix evaluation into a blocking, time-dependent network fetch.

- **C++ Nix:** Every time `tarball-ttl` expires (default: 1 hour), the evaluator stalls synchronously on HTTP requests, unpacks and NAR-hashes the tarball into `/nix/store`, and invalidates downstream evaluation caches whenever the remote branch moves ([RT017](#rt017)). Worse, unpinned `fetchTarball` is forbidden under pure flake evaluation (`--pure-eval`).
- **`iets`:** Unpinned fetches serialize evaluation behind network/store I/O and block parallel thunk graph execution until the download and store-add NAR import complete.

Occurs in `nixpkgs` (e.g., `mathcomp-word/default.nix`) with 100% precision.

## Before (slow)

```nix
let
  nixpkgs = builtins.fetchTarball "https://github.com/NixOS/nixpkgs/archive/nixos-unstable.tar.gz";
in
import nixpkgs { }
```

## After (fast)

```nix
let
  nixpkgs = builtins.fetchTarball {
    url = "https://github.com/NixOS/nixpkgs/archive/0c19708cf035f50d28eb4b2b8e7a79d4dc52f6bb.tar.gz";
    sha256 = "sha256:0000000000000000000000000000000000000000000000000000";
  };
in
import nixpkgs { }
```

## When to ignore / Edge cases

- **Prefer flake inputs or `niv`/`npins`:** In flake-based repos, move external tarballs into `flake.nix` `inputs` (locked automatically in `flake.lock` with full eval-cache support). In non-flake repos, pin an immutable commit URL plus `sha256` (or manage pins with `npins`/`niv`).
- **Intentional floating channel scripts:** Interactive maintenance or update scripts explicitly meant to pull the latest moving tarball with `--impure` can suppress this warning with `# nixperf: ignore[PERF077]`.

## See also

[PERF017](#perf017), [PERF081](#perf081), [PERF100](#perf100), [RT017](#rt017)
