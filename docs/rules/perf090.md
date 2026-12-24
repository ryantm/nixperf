# PERF090: `mkDerivation` with `dontUnpack`/`src = null` and `installPhase` still runs configure/build phases {#perf090}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF090` |
| **Slug** | `mkderivation-missing-skip-phases` |
| **Severity** | `info` |
| **Category** | `build` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF090]` |

## Overview

Wrapper derivations using `stdenv.mkDerivation` with `dontUnpack = true;` (or `src = null;`) and only an `installPhase` still run `configurePhase` and `buildPhase` setup hooks unless `dontConfigure = true; dontBuild = true;` (or an explicit `phases` list) is set, and pull in a full C compiler toolchain unless `stdenvNoCC.mkDerivation` is used.

## Why this is slow

Skipping unused phases avoids shell hook execution during builds, and switching from `stdenv.mkDerivation` to `stdenvNoCC.mkDerivation` eliminates unnecessary C compiler dependencies from the build closure.

## Bad

```nix
stdenv.mkDerivation {
  pname = "my-wrapper";
  version = "1.0";
  dontUnpack = true;
  installPhase = ''
    mkdir -p $out/bin
    cp ${./script.sh} $out/bin/my-wrapper
  '';
}
```

## Good

```nix
stdenvNoCC.mkDerivation {
  pname = "my-wrapper";
  version = "1.0";
  dontUnpack = true;
  dontConfigure = true;
  dontBuild = true;
  installPhase = ''
    mkdir -p $out/bin
    cp ${./script.sh} $out/bin/my-wrapper
  '';
}
```

## How to fix

Add `dontConfigure = true; dontBuild = true;` (or specify `phases = [ "installPhase" "fixupPhase" ];`) and switch to `stdenvNoCC.mkDerivation` when no compiler is needed.

## Related

[PERF022](#perf022), [PERF089](#perf089), [PERF091](#perf091)
