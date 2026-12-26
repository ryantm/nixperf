# PERF090 — `mkDerivation` with `dontUnpack`/`src = null` and `installPhase` still runs configure/build phases {#perf090}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF090` (`mkderivation-missing-skip-phases`) |
| **Severity** | `info` |
| **Category** | `build` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF090]` |

## Why it hurts

In Nixpkgs' generic builder (`stdenv/generic/setup.sh`), setting `dontUnpack = true` or `src = null` with a custom `installPhase` does **not** automatically skip `configurePhase` or `buildPhase`. Unless `dontConfigure = true; dontBuild = true;` (or an explicit `phases = [ "installPhase" "fixupPhase" ];`) is set, the builder still dispatches configure/build phase hooks, probes for Makefiles, and runs `preConfigure`/`postBuild` shell logic.

Additionally, using full `stdenv.mkDerivation` for pure wrapper or script-only derivations pulls the C compiler toolchain (`gcc`/`clang`, `bintools`, `glibc`) into the build-time closure, adding both evaluation-time `derivationStrict` input graph work (in C++ Nix and `iets`) and unnecessary build-time setup overhead compared to `stdenvNoCC.mkDerivation`.

## Before (slow)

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

## After (fast)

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

## When to ignore / Edge cases

- **`stdenvNoCC` already in use**: In Nixpkgs (~30% of hits), `stdenvNoCC.mkDerivation` is already used—no C compiler is pulled in, so only adding `dontConfigure = true; dontBuild = true;` (if missing) applies.
- **Setup hooks that rely on `configurePhase`/`buildPhase`**: Some language builders (e.g. `buildPythonApplication`, or hooks injected via `nativeBuildInputs`) hook into `configurePhase` or `buildPhase` even when `dontUnpack = true`. Verify hooks aren't skipped before disabling phases.
- Suppress with `# nixperf: ignore[PERF090]`.

## See also

[PERF022](#perf022), [PERF089](#perf089), [PERF091](#perf091), [RT021](#rt021)
