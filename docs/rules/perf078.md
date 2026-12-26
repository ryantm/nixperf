# PERF078 — Flake input locks a duplicate `nixpkgs` instance in `flake.lock` {#perf078}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF078` (`duplicate-nixpkgs-flake-input`) |
| **Severity** | `warning` |
| **Category** | `nixpkgs` |
| **Auto-fixable** | No (strictly advisory — `.follows` can change behavior or miss binary caches) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF078]` |

## Why it hurts

When `flake.nix` has a sibling `flake.lock`, `nixperf` walks the full transitive lock graph (both 1-hop `foo.inputs.nixpkgs` and multi-hop `foo.inputs.bar.inputs.nixpkgs` chains) to find inputs pinned to a different `nixpkgs` revision than the root flake's `nixpkgs`.

- **C++ Nix:** Every distinct `nixpkgs` revision evaluated during a build or NixOS evaluation instantiates a completely separate Nixpkgs fixpoint — adding **100–300 MiB RSS** and **200–800 ms CPU** per duplicate evaluation ([RT004](#rt004), [RT005](#rt005)) — and can pull duplicate library/toolchain versions into your runtime closure.
- **`iets`:** Each extra `nixpkgs` revision multiplies IR compilation ([RT030](#rt030)) and allocates a full additional package-set thunk graph into bump-allocated worker arenas without mid-eval reclamation.

## Before (slow)

```nix
{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    home-manager.url = "github:nix-community/home-manager";
  };
  outputs = { self, nixpkgs, home-manager }: { };
}
```

## After (fast)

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

## When to ignore / Edge cases

**Strictly advisory — never auto-fixed:** `PERF078` intentionally does **not** emit an automatic fix because adding `inputs.<name>.inputs.nixpkgs.follows = "nixpkgs";` alters the Nixpkgs revision seen by `<name>`:

- **Compatibility risk:** `<name>` may depend on a specific Nixpkgs release branch (e.g., `release-24.11` vs `nixos-unstable`) or patched packages; forcing `.follows` can break builds or module assertions.
- **Binary cache misses:** Upstream inputs that publish prebuilt binaries to Cachix or Attic build against their *own* pinned `nixpkgs`. Overriding their `nixpkgs` with `.follows` changes derivation hashes and can trigger expensive local rebuilds (for example, LLVM, Rust toolchains, or browsers) that cost far more time than saving 200 ms of evaluation.
- **Unused transitive inputs:** If a transitive input's `nixpkgs` is never evaluated (e.g., only used for that input's `devShells`), duplicate lock entries only increase `flake.lock` size, not eval RSS.

Always run `nix flake lock --update-input <name>`, verify builds succeed, and check `--dry-run` for unexpected local rebuilds before keeping `.follows`. Suppress intentional independent pins with `# nixperf: ignore[PERF078]`.

## See also

[PERF014](#perf014), [PERF072](#perf072), [PERF079](#perf079), [RT004](#rt004), [RT005](#rt005), [RT030](#rt030)
