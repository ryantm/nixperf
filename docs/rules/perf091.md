# PERF091 — Custom `buildPhase` invokes `make` without `-j$NIX_BUILD_CORES` {#perf091}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF091` (`single-core-build-phase`) |
| **Severity** | `warning` |
| **Category** | `build` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF091]` |

## Why it hurts

Nixpkgs' default `buildPhase` automatically passes `-j$NIX_BUILD_CORES` to `make` when `enableParallelBuilding = true` is set. When a derivation defines a custom `buildPhase` string that invokes `make` directly without `-j$NIX_BUILD_CORES` (and without `MAKEFLAGS` or `enableParallelBuilding = true`), GNU Make defaults to `-j1`, serializing compilation onto a single CPU core regardless of machine core count or `--cores` settings.

While this does not change Nix evaluation cost in C++ Nix or `iets`, it causes up to N-times slower wall-clock build latency on multi-core developer workstations and CI builders.

## Before (slow)

```nix
stdenv.mkDerivation {
  pname = "widget";
  version = "1.0";
  src = ./.;
  buildPhase = ''
    runHook preBuild
    make all
    runHook postBuild
  '';
}
```

## After (fast)

```nix
stdenv.mkDerivation {
  pname = "widget";
  version = "1.0";
  src = ./.;
  buildPhase = ''
    runHook preBuild
    make -j$NIX_BUILD_CORES all
    runHook postBuild
  '';
}
```

## When to ignore / Edge cases

- **Non-parallel-safe Makefiles**: Some legacy Makefiles have missing target dependencies and race under `-j`. If parallel builds fail nondeterministically, leave `make` single-threaded, document why, and suppress with `# nixperf: ignore[PERF091]`.
- **Prefer default `buildPhase` when possible**: If you only need extra targets or flags, use `makeFlags = [ "all" ]; enableParallelBuilding = true;` instead of overriding `buildPhase` altogether.
- Trivial targets such as `make clean` and `make install` are automatically ignored by the linter.

## See also

[PERF089](#perf089), [PERF090](#perf090), [PERF123](#perf123)
