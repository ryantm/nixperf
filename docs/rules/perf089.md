# PERF089: `runCommand` spawns a full `stdenv` builder sandbox for a trivial static file or symlink {#perf089}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF089` |
| **Slug** | `heavy-builder-for-static-file` |
| **Severity** | `info` |
| **Category** | `build` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF089]` |

## Overview

Using `pkgs.runCommand` or `pkgs.runCommandLocal` solely to run `echo ... > $out`, `printf ... > $out`, a plain `cat <<EOF > $out` heredoc, or a single `ln -s ... $out` spawns a full `stdenv` builder sandbox and shell setup for work that Nix can do much more cheaply.

## Why this is slow

Every `runCommand` derivation initializes a build sandbox, sets up `stdenv` environment hooks, executes bash, and records a separate derivation build. Dedicated helpers like `pkgs.writeText`, `pkgs.writeTextFile`, `pkgs.linkFarm`, or `builtins.toFile` avoid unnecessary shell/sandbox overhead.

## Bad

```nix
pkgs.runCommand "config" { } "echo 'port=8080' > $out"
```

## Good

```nix
pkgs.writeText "config" "port=8080\n"
```

## How to fix

Use `pkgs.writeText` / `pkgs.writeTextFile` for static text files (or `builtins.toFile` when there are no store-path references), and `pkgs.linkFarm` or `pkgs.runCommandNoCC` for simple symlinks.

## Related

[PERF090](#perf090), [PERF091](#perf091)
