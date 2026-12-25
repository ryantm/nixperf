# PERF065: Same static path read multiple times via `readFile`/`readDir`/`importJSON`/`importTOML` in one file {#perf065}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF065` |
| **Slug** | `repeated-static-read-file` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF065]` |

## Overview

Calling `builtins.readFile`, `builtins.readDir`, `lib.importJSON`, or `lib.importTOML` multiple times on the exact same static path (e.g., `./ca.cert.pem` or `./packages.toml`) within a single Nix file performs redundant filesystem I/O, JSON/TOML parsing, and duplicate allocations.

## Why this is slow

Nix does not automatically deduplicate separate `builtins.readFile ./foo` AST nodes. Each call opens, reads, and allocates a fresh string in evaluator memory. Hoisting the read into a shared `let` binding ensures the file is read once and shared by pointer across all uses.

## Bad

```nix
{
  certA = builtins.readFile ./ca.cert.pem;
  certB = builtins.readFile ./ca.cert.pem;
}
```

## Good

```nix
let
  caCert = builtins.readFile ./ca.cert.pem;
in
{
  certA = caCert;
  certB = caCert;
}
```

## How to fix

Bind `builtins.readFile ./path` once in an enclosing `let` binding and reference that binding everywhere the file contents are needed.

## Related

[PERF020](#perf020), [PERF021](#perf021)
