# PERF072: `import nixpkgs { inherit system; }` in a flake re-instantiates Nixpkgs instead of `legacyPackages.${system}` {#perf072}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF072` |
| **Slug** | `flake-import-nixpkgs-system-only` |
| **Severity** | `warning` |
| **Category** | `nixpkgs` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF072]` |

## Overview

Calling `import nixpkgs { inherit system; }` (with only `system` and no `config`, `overlays`, or `crossSystem`) inside a flake evaluates a fresh Nixpkgs fixpoint instead of reusing the already-instantiated `nixpkgs.legacyPackages.${system}`.

## Why this is slow

Every `import nixpkgs { ... }` call evaluates a brand-new Nixpkgs fixpoint (~50–250 MiB RSS and ~150–400 ms CPU) and bypasses Nix's flake evaluation cache sharing across outputs and inputs. When no custom `config`, `overlays`, or `crossSystem` are needed, `nixpkgs.legacyPackages.${system}` reuses the cached package set directly.

## Bad

```nix
pkgs = import nixpkgs { inherit system; };
```

## Good

```nix
pkgs = nixpkgs.legacyPackages.${system};
```

## How to fix

Replace `import nixpkgs { inherit system; }` with `nixpkgs.legacyPackages.${system}`. Safe deterministic rewrite via `nixperf lint -fix` (only triggers on `flake.nix` or `inputs.nixpkgs` when `system` is the sole attribute).

## Related

[PERF014](#perf014), [PERF015](#perf015)
