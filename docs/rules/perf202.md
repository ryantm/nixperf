# PERF202 — Deprecated `lib.overrideDerivation` or no-op `.override { }` / `.overrideAttrs { }` {#perf202}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF202` |
| **Slug** | `deprecated-override-derivation` |
| **Severity** | `warning` |
| **Category** | `nixpkgs` |
| **Auto-fixable** | No (advisory) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF202]` |

## Why it hurts

This rule flags two costly derivation-override anti-patterns that duplicate full package evaluation (22 real sites across Nixpkgs):

1. **`lib.overrideDerivation drv f`** (deprecated in Nixpkgs): forces the already-instantiated `drv.drvAttrs` attrset (triggering full `mkDerivation` evaluation of the original package), bypasses `finalAttrs` fixed-point overrides, and re-runs `derivation` on the merged low-level attributes — effectively evaluating the package **twice** while breaking downstream `.overrideAttrs` composability.
2. **No-op `.override { }`, `.overrideAttrs { }`, `.overrideAttrs (_: { })`, or `.overrideAttrs (_: _: { })`**: re-executes `callPackage` argument splicing and `stdenv.mkDerivation` setup hooks from scratch to produce an identical derivation with zero attribute changes.

- **C++ Nix**: Each redundant override roughly **doubles derivation evaluation CPU and Boehm GC memory** (hundreds of KiB of `Env` frames, attrsets, and thunks per package), driving [RT021](#rt021).
- **`iets`**: Both the original and re-evaluated derivation attrset graphs stay permanently resident in worker bump arenas, doubling memory footprint per overridden package.

## Before (slow)

```nix
{
  a = lib.overrideDerivation pkgs.hello (old: {
    doCheck = false;
  });
  b = pkgs.hello.overrideAttrs (_: { });
  c = pkgs.hello.override { };
}
```

## After (fast)

```nix
{
  a = pkgs.hello.overrideAttrs (old: {
    doCheck = false;
  });
  b = pkgs.hello;
  c = pkgs.hello;
}
```

## When to ignore / Edge cases

- **Non-`mkDerivation` raw `builtins.derivation` values**: `drv.overrideAttrs` only exists on derivations produced by `stdenv.mkDerivation` (or builders that attach `overrideAttrs`). Raw `builtins.derivation` values lack `.overrideAttrs`; only in that rare case is `lib.overrideDerivation` required.
- **Intentional scope refresh**: Rarely, tests call `.override { }` to verify that a package exposes a working `override` function; suppress those tests with `# nixperf: ignore[PERF202]`.
- **Chained non-empty overrides**: Consecutive non-empty overrides are flagged by [PERF169](#perf169).

## See also

[PERF015](#perf015), [PERF169](#perf169), [RT021](#rt021)
