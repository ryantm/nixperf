# PERF123 — `wrapProgram`/`makeWrapper` repeats `--prefix`/`--suffix` on the same env var {#perf123}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF123` (`wrap-program-repeated-prefix`) |
| **Severity** | `warning` |
| **Category** | `build` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF123]` |

## Why it hurts

Every `--prefix VAR : val` or `--suffix VAR : val` flag passed to `wrapProgram` or `makeWrapper` emits a separate shell assignment line (`export VAR="val${VAR:+:$VAR}"`) in the generated wrapper script (or repeated `setenv`/concat operations in `makeBinaryWrapper`). As documented in [NixOS/nixpkgs#225871](https://github.com/NixOS/nixpkgs/issues/225871), repeating `--prefix` or `--suffix` for the same environment variable (`PATH`, `QT_PLUGIN_PATH`, `XDG_DATA_DIRS`, `PERL5LIB`, `GI_TYPELIB_PATH`) causes quadratic shell-string expansion on every binary launch—adding **100 ms+ startup latency** to wrapped CLI and GUI programs while bloating wrapper scripts.

Pre-joining the paths once at Nix evaluation time with `lib.makeBinPath`, `lib.makeLibraryPath`, or `lib.makeSearchPath` (which runs single-pass `builtins.concatStringsSep` in C++ Nix and `iets`) emits a single `--prefix` / `--suffix` statement per variable with O(1) runtime wrapper cost.

## Before (slow)

```nix
postFixup = ''
  wrapProgram $out/bin/app \
    --prefix PATH : ${pkgs.coreutils}/bin \
    --prefix PATH : ${pkgs.gnugrep}/bin \
    --prefix PATH : ${pkgs.gnused}/bin \
    --prefix PATH : ${pkgs.jq}/bin
'';
```

## After (fast)

```nix
postFixup = ''
  wrapProgram $out/bin/app \
    --prefix PATH : ${
      lib.makeBinPath [
        pkgs.coreutils
        pkgs.gnugrep
        pkgs.gnused
        pkgs.jq
      ]
    }
'';
```

## When to ignore / Edge cases

- **Multiple distinct `wrapProgram` invocations in one phase**: If a single `postFixup` string wraps 4+ *different* binaries each with a single `--prefix PATH` flag, each generated wrapper only has one `--prefix` and does not suffer quadratic expansion. Check whether the repeated flags target the **same** `wrapProgram`/`makeWrapper` invocation, and suppress false positives on multi-binary phases with `# nixperf: ignore[PERF123]`.
- **Binary wrappers**: For performance-critical CLI tools, also consider `makeBinaryWrapper` in `nativeBuildInputs` instead of shell-based `makeWrapper` to eliminate `/bin/sh` startup overhead completely.

## See also

[PERF089](#perf089), [PERF090](#perf090), [PERF091](#perf091)
