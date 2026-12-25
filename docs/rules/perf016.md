# PERF016: Unfiltered `./.` root path copied directly into Nix store {#perf016}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF016` |
| **Slug** | `unfiltered-root-path` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-Fixable** | No (manual refactor) |
| **Suppress** | `# nixperf: ignore[PERF016]` |

## Overview

Assigning `src = ./.;`, calling `builtins.path { path = ./.; ... }` without a `filter`, or interpolating `"${./.}"` copies the entire directory tree (including `.git`, `target`, `result`, `node_modules`) into the Nix store.

## Why this is slow

During evaluation, interpolating or passing `./.` hashes and copies every file under the repository root into `/nix/store`. Any edit to an unrelated file (like `README.md` or `.git`) invalidates the store path and triggers full re-hashing and rebuilds.

**Evaluation impact:** Heavy disk I/O, evaluation latency spikes, and frequent cache invalidation.

## Bad

```nix
stdenv.mkDerivation {
  pname = "app";
  version = "1.0";
  src = ./.;
}
```

## Good

```nix
stdenv.mkDerivation {
  pname = "app";
  version = "1.0";
  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.unions [ ./src ./Cargo.toml ./Cargo.lock ];
  };
}
```

## How to fix

Filter sources with `lib.fileset.toSource`, `lib.cleanSource ./.`, or `builtins.path { path = ./.; filter = ...; }`.

## Caveats

Inside a flake, `./.` already copies only git-tracked files, but still includes every tracked file (docs, tests, lockfiles) and busts build caches on unrelated edits.

## Related

[PERF020](#perf020), [RT006](#rt006)
