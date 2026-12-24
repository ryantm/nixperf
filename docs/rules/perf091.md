# PERF091: Custom `buildPhase` invokes `make` without `-j$NIX_BUILD_CORES` {#perf091}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF091` |
| **Slug** | `single-core-build-phase` |
| **Severity** | `warning` |
| **Category** | `build` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF091]` |

## Overview

A custom `buildPhase` inside `mkDerivation` invokes `make` without `-j$NIX_BUILD_CORES` (and without `enableParallelBuilding = true;`), forcing single-threaded compilation.

## Why this is slow

Unlike the default `stdenv` `buildPhase` when `enableParallelBuilding = true;`, a custom `buildPhase = "make all";` runs with 1 job regardless of how many CPU cores are allocated to Nix, turning 10-second parallel builds into multi-minute bottlenecks.

## Bad

```nix
stdenv.mkDerivation {
  pname = "demo";
  version = "1.0";
  src = ./src;
  buildPhase = "make all";
}
```

## Good

```nix
stdenv.mkDerivation {
  pname = "demo";
  version = "1.0";
  src = ./src;
  buildPhase = "make -j$NIX_BUILD_CORES all";
}
```

## How to fix

Pass `-j$NIX_BUILD_CORES` to `make` (or remove the custom `buildPhase` and set `enableParallelBuilding = true;` + `buildFlags = [ "all" ];`). Suppress with `# nixperf: ignore[PERF091]` if the upstream Makefile has known parallel race conditions.

## Related

[PERF090](#perf090)
