# PERF089 — `runCommand` spawns a full `stdenv` builder sandbox for a trivial static file or symlink {#perf089}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF089` (`heavy-builder-for-static-file`) |
| **Severity** | `info` |
| **Category** | `build` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF089]` |

## Why it hurts

`pkgs.runCommand` (as opposed to `pkgs.writeText`, `pkgs.linkFarm`, or `builtins.toFile`) instantiates a full `stdenv` derivation and spawns a Linux/macOS build sandbox, `/bin/sh` process, and stdenv setup hook just to execute a one-line `echo ... > $out`, `printf ... > $out`, simple `cat <<EOF > $out` heredoc, or `ln -s ... $out`.

At evaluation time, `runCommand` forces the heavier `stdenv` closure into `derivationStrict` in both C++ Nix and `iets` (and increases `derivationStrict` instantiation overhead). At build time, spawning a sandboxed bash builder for trivial files adds tens to hundreds of milliseconds of fork/sandbox latency per derivation—especially noticeable in NixOS system builds with dozens of generated config files.

## Before (slow)

```nix
pkgs.runCommand "motd" { } ''
  echo "Welcome" > $out
''
```

## After (fast)

```nix
pkgs.writeText "motd" ''
  Welcome
''
```

## When to ignore / Edge cases

- **Store references vs `builtins.toFile`**: `pkgs.writeText` supports store-path references (string context) via `passAsFile` and `stdenvNoCC`; `builtins.toFile` avoids a build derivation completely during evaluation, **but** forbids store-path references in the content.
- **Symlinks & directories**: For symlinks, prefer `pkgs.linkFarm` (or `pkgs.runCommandLocal` / `pkgs.runCommandNoCC` when a single raw symlink output is required).
- **Shell expansion**: If the command deliberately relies on runtime shell variables or `nativeBuildInputs` rather than static text, `runCommandLocal` or `runCommand` is appropriate; suppress with `# nixperf: ignore[PERF089]`.

## See also

[PERF090](#perf090), [PERF091](#perf091), [PERF123](#perf123), [RT021](#rt021)
