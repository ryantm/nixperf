# PERF077: `builtins.fetchTarball` without a `sha256`/`hash` re-downloads on TTL expiry during evaluation {#perf077}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF077` |
| **Slug** | `unpinned-fetch-tarball` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF077]` |

## Overview

Calling `builtins.fetchTarball` with a plain URL string or an attribute set missing `sha256`/`hash` forces Nix to re-fetch and re-hash the remote tarball over the network every time `tarball-ttl` expires (default: 1 hour).

## Why this is slow

Unpinned `builtins.fetchTarball` introduces blocking network latency directly inside Nix evaluation, invalidates downstream evaluation caches whenever upstream moves, and fails in pure flake evaluation mode (`--pure-eval`).

## Bad

```nix
builtins.fetchTarball "https://github.com/NixOS/nixpkgs/archive/nixos-unstable.tar.gz"
```

## Good

```nix
builtins.fetchTarball {
  url = "https://github.com/NixOS/nixpkgs/archive/<commit-rev>.tar.gz";
  sha256 = "sha256-...";
}
```

## How to fix

Pin an immutable commit URL with a `sha256` (or `hash`) attribute, or manage the dependency as a locked flake input in `flake.nix` / `flake.lock`.

## Related

[PERF017](#perf017), [PERF020](#perf020)
