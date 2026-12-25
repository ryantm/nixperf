# PERF236: Abstract taint propagation detected indirect unfiltered repo-root `src` or hidden Import From Derivation (IFD) {#perf236}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF236` |
| **Slug** | `taint-repo-root-or-ifd` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF236]` |

## Overview

Using **abstract interpretation** over a scoped taint lattice (Cousot & Cousot, POPL 1977), `PERF236` propagates two high-cost taints across `let` bindings and string interpolations:

1. **`RepoRoot` taint** (`./.`, `../.`, `self`) — cleared by sanitizers (`lib.fileset.toSource`, `lib.cleanSource`, `cleanSourceWith`, `filterSource`, `builtins.path { filter = ...; }`), flagged when flowing indirectly into `src = <var>;`.
2. **`Derivation` taint** (`mkDerivation`, `runCommand*`, `writeText*`, `writeShell*`, `symlinkJoin`, `builtins.derivation`) — propagated through `"${drv}/..."` and `.outPath`/`.out`, flagged when flowing into evaluation-time I/O (`readFile`, `readDir`, `pathExists`, `import`, `importJSON`, `importTOML`) as a hidden Import From Derivation (IFD).

## Why this is slow

- Unfiltered repo-root `src` copies `.git/` and unrelated files into `/nix/store`, invalidating build caches on every edit.
- Hidden IFDs force Nix to pause evaluation and synchronously build derivations before evaluation can continue.

## Bad

```nix
let
  root = ./.;
in
pkgs.stdenv.mkDerivation { name = "app"; src = root; }
```

```nix
let
  generated = pkgs.runCommand "gen" { } "echo '{}' > $out";
  jsonPath = "${generated}";
in
builtins.fromJSON (builtins.readFile jsonPath)
```

## Good

```nix
let
  src = lib.fileset.toSource { root = ./.; fileset = ./src; };
in
pkgs.stdenv.mkDerivation { name = "app"; inherit src; }
```

## How to fix

Filter repository-root paths with `lib.fileset.toSource` or `lib.cleanSource` before assigning `src`, and eliminate evaluation-time reads of derivation outputs.

## Related

[PERF016](#perf016), [PERF017](#perf017), [RT007](#rt007), [RT024](#rt024)
