# PERF015: Chained or repeated `pkgs.extend` / `pkgs.appendOverlays` re-evaluates Nixpkgs {#perf015}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF015` |
| **Slug** | `repeated-pkgs-extend` |
| **Severity** | `error` |
| **Category** | `nixpkgs` |
| **Auto-Fixable** | No (manual refactor) |
| **Suppress** | `# nixperf: ignore[PERF015]` |

## Overview

Each `pkgs.extend` or `pkgs.appendOverlays` call re-evaluates the entire Nixpkgs fixpoint.

## Why this is slow

`pkgs.extend` creates a new fixed point over all of Nixpkgs, discarding memoized package thunks from the prior `pkgs` instance and duplicating live memory.

**Evaluation impact:** 100–300 MiB RSS and hundreds of milliseconds per extra `extend` call; triggers [RT004](#rt004) and [RT005](#rt005).

## Bad

```nix
(pkgs.extend overlayA).extend overlayB
```

## Good

```nix
pkgs.extend (lib.composeExtensions overlayA overlayB)
```

## How to fix

Compose overlays once with `lib.composeManyExtensions` (or pass all overlays in `import nixpkgs { overlays = [ ... ]; }` / `nixpkgs.overlays`).

## Caveats

In NixOS configurations, prefer declaring overlays via `nixpkgs.overlays` so only a single Nixpkgs fixpoint is evaluated.

## Related

[PERF014](#perf014), [RT004](#rt004), [RT005](#rt005)
