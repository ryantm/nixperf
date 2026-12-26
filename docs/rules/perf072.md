# PERF072 — `import nixpkgs { inherit system; }` in a flake re-instantiates Nixpkgs instead of `legacyPackages.${system}` {#perf072}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF072` (`flake-import-nixpkgs-system-only`) |
| **Severity** | `warning` |
| **Category** | `nixpkgs` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF072]` |

## Why it hurts

In a flake, `nixpkgs` already exposes pre-configured per-system package sets at `nixpkgs.legacyPackages.${system}`. Writing `import nixpkgs { inherit system; }` (with no custom `config`, `overlays`, or `crossSystem`) bypasses that shared attribute and instantiates a brand-new Nixpkgs fixpoint from scratch.

- **C++ Nix:** Evaluates the entire Nixpkgs stage/bootstrap fixpoint (`pkgs/top-level/all-packages.nix`, `stdenv`, `splice`, `lib`) all over again — costing **50–250 MiB extra RSS** and **150–400 ms extra CPU** per redundant instantiation — and misses Nix's flake eval-cache sharing across flake outputs and inputs ([RT004](#rt004), [RT005](#rt005)).
- **`iets`:** Instantiates an entire second Nixpkgs thunk graph and allocates tens of thousands of package-set bindings permanently into bump-allocated worker arenas, multiplying both RSS and IR compilation overhead ([RT030](#rt030)).

## Before (slow)

```nix
{
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  outputs = { self, nixpkgs }:
    let
      system = "x86_64-linux";
      pkgs = import nixpkgs { inherit system; };
    in
    {
      packages.${system}.default = pkgs.hello;
    };
}
```

## After (fast)

```nix
{
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  outputs = { self, nixpkgs }:
    let
      system = "x86_64-linux";
      pkgs = nixpkgs.legacyPackages.${system};
    in
    {
      packages.${system}.default = pkgs.hello;
    };
}
```

## When to ignore / Edge cases

- **Custom `config`, `overlays`, or `crossSystem`:** If you genuinely pass `config.allowUnfree = true`, `overlays = [ ... ]`, or `crossSystem`, `legacyPackages.${system}` cannot supply those settings and this rule does **not** fire (it triggers only when `system` is the sole argument).
- **Avoid `pkgs.extend` per output:** If you only need one or two extra packages, prefer `pkgs.callPackage ./pkg.nix { }` on `nixpkgs.legacyPackages.${system}` rather than creating a whole new `import nixpkgs` fixpoint just for an overlay.
- Suppress exceptions with `# nixperf: ignore[PERF072]`.

## See also

[PERF014](#perf014), [PERF015](#perf015), [PERF078](#perf078), [PERF079](#perf079), [RT004](#rt004), [RT005](#rt005)
