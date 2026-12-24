# PERF123: `wrapProgram`/`makeWrapper` repeats `--prefix`/`--suffix` on the same env var {#perf123}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF123` |
| **Slug** | `wrap-program-repeated-prefix` |
| **Severity** | `warning` |
| **Category** | `build` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF123]` |

## Overview

Calling `wrapProgram` or `makeWrapper` with many separate `--prefix VAR` or `--suffix VAR` flags targeting the same environment variable (e.g. `PATH`, `QT_PLUGIN_PATH`, `PERL5LIB`, `XDG_DATA_DIRS`) emits a separate shell assignment per flag in the generated wrapper script.

## Why this is slow

As documented in [NixOS/nixpkgs#225871](https://github.com/NixOS/nixpkgs/issues/225871), repeated `--prefix`/`--suffix` statements on the same variable cause quadratic string manipulation inside the wrapper shell script on every binary invocation — adding **100 ms+ startup latency** to wrapped programs.

## Bad

```nix
postFixup = ''
  wrapProgram $out/bin/app \
    --prefix PATH : ${a}/bin \
    --prefix PATH : ${b}/bin \
    --prefix PATH : ${c}/bin \
    --prefix PATH : ${d}/bin
'';
```

## Good

```nix
postFixup = ''
  wrapProgram $out/bin/app \
    --prefix PATH : ${lib.makeBinPath [ a b c d ]}
'';
```

## How to fix

Pre-concatenate paths once with `lib.makeBinPath`, `lib.makeLibraryPath`, or `lib.makeSearchPath`, and pass a single `--prefix` / `--suffix` flag per environment variable.

## Related

[PERF089](#perf089), [PERF090](#perf090)
