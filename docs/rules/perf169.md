# PERF169: Chained `.overrideAttrs` or `.override` calls re-evaluate `mkDerivation` and hooks multiple times {#perf169}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF169` |
| **Slug** | `chained-package-override` |
| **Severity** | `warning` |
| **Category** | `nixpkgs` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF169]` |

## Overview

Chaining `(pkg.overrideAttrs f).overrideAttrs g` or `(pkg.override a).override b` constructs and evaluates a throwaway intermediate derivation, running `callPackage`/`mkDerivation` and `stdenv` hook composition at every layer.

## Why this is slow

Measured on `pkgs.hello`:
- Chained `.overrideAttrs` incurs **+132% extra GC allocations (~285 KiB per derivation)**, **60% more thunks**, and **62% more `Env` frames and Nix calls**.
- Chained `.override` incurs **+31% extra GC allocations (~144 KiB per derivation)** and **50% more thunks, `Env` frames, and Nix calls**.

## Bad

```nix
(pkgs.hello.overrideAttrs (_: { A = "1"; })).overrideAttrs (_: { B = "2"; })
```

## Good

```nix
pkgs.hello.overrideAttrs (_: { A = "1"; B = "2"; })
```

## How to fix

Combine consecutive `.overrideAttrs` or `.override` calls into a single call.

## Related

[PERF015](#perf015), [PERF096](#perf096), [RT021](#rt021)
