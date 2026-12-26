# PERF015: Chained or repeated `pkgs.extend` / `pkgs.appendOverlays` re-evaluates Nixpkgs {#perf015}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF015` |
| **Slug** | `repeated-pkgs-extend` |
| **Severity** | `error` |
| **Category** | `nixpkgs` |
| **Auto-fixable** | No (manual refactor) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF015]` |

## Why it hurts

Every `pkgs.extend overlay` or `pkgs.appendOverlays [ ... ]` constructs a brand-new Nixpkgs fixed point over all 25,000+ package bindings. Chaining `(pkgs.extend overlayA).extend overlayB` evaluates an intermediate Nixpkgs fixpoint solely to throw it away and build another:

- **C++ Nix**: Each extra `extend`/`appendOverlays` adds **100–300 MiB Peak RSS** and hundreds of milliseconds of CPU while pinning the intermediate fixpoint's closure environments in Boehm GC memory ([RT004](#rt004), [RT005](#rt005)).
- **`iets`**: All intermediate fixpoint tables and package thunks are bump-allocated permanently in worker arenas, multiplying memory footprint and redundant parallel thunk evaluation.

## Before (slow)

```nix
# Evaluates two separate Nixpkgs fixpoints in sequence
(pkgs.extend overlayA).extend overlayB

# Even worse: chaining appendOverlays across multiple layers
(pkgs.appendOverlays [ overlayA ]).appendOverlays [ overlayB overlayC ]
```

## After (fast)

```nix
# Compose overlays first so only one Nixpkgs fixpoint is constructed
pkgs.extend (lib.composeManyExtensions [ overlayA overlayB ])

# Best: pass all overlays once at Nixpkgs instantiation time
import nixpkgs {
  inherit system;
  overlays = [ overlayA overlayB overlayC ];
}
```

In NixOS modules, declare overlays via `nixpkgs.overlays = [ ... ];` instead of calling `pkgs.extend` inside individual modules.

## When to ignore / Edge cases

- **Small local fixpoints**: Calling `.extend` on a tiny user-defined `lib.makeExtensible` scope (a few dozen attributes) is cheap compared to extending full `pkgs`. If a variable happens to be named `pkgs` but holds a small custom scope, suppress with `# nixperf: ignore[PERF015]`.
- **Overlay order**: `lib.composeManyExtensions [ a b ]` applies `a` then `b`, matching `(pkgs.extend a).extend b`.

## See also

[RT004](#rt004), [RT005](#rt005), [PERF014](#perf014)
