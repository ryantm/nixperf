# PERF078: Flake input locks a duplicate `nixpkgs` instance in `flake.lock` {#perf078}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF078` |
| **Slug** | `duplicate-nixpkgs-flake-input` |
| **Severity** | `warning` |
| **Category** | `nixpkgs` |
| **Auto-Fixable** | No (advisory — `.follows` can change behavior) |
| **Suppress** | `# nixperf: ignore[PERF078]` |

## Overview

When `flake.nix` has a sibling `flake.lock`, `nixperf` traverses the full transitive lock graph (both 1-hop `foo.inputs.nixpkgs` and multi-hop `foo.inputs.bar.inputs.nixpkgs` chains) to detect inputs locking a different `nixpkgs` revision than the root flake's `nixpkgs`.

## Why this is slow

Each distinct locked `nixpkgs` revision evaluated by your flake instantiates a separate Nixpkgs fixpoint (**100–300 MiB extra RSS and 200–800 ms extra CPU** per duplicate evaluation) and can pull duplicate package versions into your runtime closure.

## Caution before fixing

`PERF078` is intentionally **not** auto-fixed because adding `inputs.<name>.inputs.nixpkgs.follows = "nixpkgs";` changes the Nixpkgs version seen by `<name>`:
- It may break compatibility if `<name>` depends on a specific Nixpkgs release branch.
- It may **miss upstream binary caches** (e.g., Cachix) built against `<name>`'s own pinned `nixpkgs` revision, causing local rebuilds.

Always test your builds and cache hits after adding `.follows`.

## Bad

```nix
{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    home-manager.url = "github:nix-community/home-manager";
  };
  outputs = { self, nixpkgs, home-manager }: { };
}
```

## Good

```nix
{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    home-manager = {
      url = "github:nix-community/home-manager";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };
  outputs = { self, nixpkgs, home-manager }: { };
}
```

## How to fix

Add `inputs.<name>.inputs.nixpkgs.follows = "nixpkgs";`, run `nix flake lock --update-input <name>`, and verify that builds still succeed and hit expected binary caches.

## Related

[PERF014](#perf014), [PERF072](#perf072), [PERF079](#perf079)
