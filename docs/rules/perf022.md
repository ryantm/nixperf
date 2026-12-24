# PERF022: `mkDerivation rec { ... }` instead of `finalAttrs:` fixed-point {#perf022}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF022` |
| **Slug** | `mkderivation-rec` |
| **Severity** | `info` |
| **Category** | `nixpkgs` |
| **Auto-Fixable** | No (manual refactor) |
| **Suppress** | `# nixperf: ignore[PERF022]` |

## Overview

Using `rec { ... }` with `mkDerivation` allocates recursive closure environments and prevents `overrideAttrs` from updating dependent attributes cleanly.

## Why this is slow

With `rec`, attributes like `src` capture the pre-override `version` statically inside a recursive `Env`. Using `finalAttrs: { ... }` lets `mkDerivation` resolve overrides cleanly through a single fixed-point without extra `rec` frames.

**Evaluation impact:** Extra recursive `Env` overhead and broken/redundant re-evaluation on `overrideAttrs`.

## Bad

```nix
stdenv.mkDerivation rec {
  pname = "foo";
  version = "1.0";
  src = fetchFromGitHub { rev = "v${version}"; };
}
```

## Good

```nix
stdenv.mkDerivation (finalAttrs: {
  pname = "foo";
  version = "1.0";
  src = fetchFromGitHub { rev = "v${finalAttrs.version}"; };
})
```

## How to fix

Convert `stdenv.mkDerivation rec { ... }` to `stdenv.mkDerivation (finalAttrs: { ... })` and reference `finalAttrs.version`, `finalAttrs.pname`, etc.

## Caveats

Older custom derivation builders that do not support the function-argument `finalAttrs:` protocol still require `let` or `rec`.

## Related

[PERF019](#perf019)
