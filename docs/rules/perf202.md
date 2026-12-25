# PERF202: `deprecated-override-derivation` {#perf202}

- **Severity**: `warning`
- **Category**: `nixpkgs`
- **Auto-fix**: No (advisory)

## Problem

`lib.overrideDerivation` forces the already-evaluated `drv.drvAttrs`, breaks `finalAttrs` fixed-point overrides, and evaluates `stdenv.mkDerivation` twice. Likewise, calling `.override { }`, `.overrideAttrs { }`, or `.overrideAttrs (_: { })` re-evaluates `callPackage` and `mkDerivation` (along with all setup hooks and dependency splicing) for zero attribute changes.

```nix
# Slow and deprecated: duplicates derivation evaluation
lib.overrideDerivation pkgs.hello (old: { doCheck = false; })
pkgs.hello.overrideAttrs (_: { })
```

## Fix

Use `drv.overrideAttrs (finalAttrs: previousAttrs: { ... })` instead of `lib.overrideDerivation`, and remove no-op `.override { }` / `.overrideAttrs { }` calls:

```nix
pkgs.hello.overrideAttrs (old: { doCheck = false; })
pkgs.hello
```
