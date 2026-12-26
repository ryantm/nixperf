# PERF236 — Abstract taint propagation detected indirect unfiltered repo-root `src` or hidden Import From Derivation (IFD) {#perf236}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF236` (`taint-repo-root-or-ifd`) |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | No (advisory) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

Using abstract interpretation over a scoped taint lattice, `PERF236` tracks two expensive taints across `let` bindings, attribute selections (`.outPath`/`.out`), and string interpolations (`"${drv}/..."`):

1. **Indirect unfiltered `RepoRoot` taint** (`./.`, `../.`, `self` flowing into `src = root;` without a sanitizer like `lib.fileset.toSource`, `lib.cleanSource`, `filterSource`, or `builtins.path { filter = ...; }`): Forces both C++ Nix and `iets` to walk, NAR-serialize, SHA-256 hash, and copy the entire repository—including `.git/`, build artifacts, and docs—into `/nix/store`, busting derivation caches on every unrelated file edit.
2. **Hidden Import From Derivation (IFD)** (`mkDerivation`, `runCommand*`, `writeText*`, `symlinkJoin`, `builtins.derivation` flowing into `readFile`, `readDir`, `pathExists`, `import`, `importJSON`, or `importTOML`): Halts expression evaluation mid-flight to synchronously realize a build derivation before evaluation can continue, destroying parallelism on both C++ Nix (`eval-cores > 1`) and `iets` and breaking pure-eval CI checks.

In `nixpkgs` precision audits, all 3 hits (100% precision) were genuine taint-tracked hidden IFDs.

## Before (slow)

```nix
# 1. Indirect unfiltered repo-root copy
let
  root = ./.;
in
pkgs.stdenv.mkDerivation { name = "app"; src = root; }
```

```nix
# 2. Hidden IFD via string interpolation
let
  generated = pkgs.runCommand "gen" { } "echo '{}' > $out";
  jsonPath = "${generated}";
in
builtins.fromJSON (builtins.readFile jsonPath)
```

## After (fast)

```nix
# 1. Filter explicitly with lib.fileset.toSource
let
  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.unions [ ./src ./Cargo.toml ./Cargo.lock ];
  };
in
pkgs.stdenv.mkDerivation { name = "app"; inherit src; }
```

```nix
# 2. Compute in pure Nix, commit the generated file, or defer reading to build time
let
  data = builtins.fromJSON (builtins.readFile ./generated.json);
in
data
```

## When to ignore / Edge cases

- **Flake `self` already copied to store**: Inside a Nix flake, `self` is already copied into `/nix/store`, so `src = self` doesn't re-copy `.git/`—**however**, it still invalidates every derivation's input hash whenever any file in the repo changes (like `README.md`), so `lib.fileset.toSource` is still strongly recommended.
- **Intentional IFD tools** (e.g., `dhallToNix`, `cabal2nix` in developer-only workflows where `--allow-import-from-derivation` is accepted): Suppress with `# nixperf: ignore[PERF236]`.

## See also

[PERF016](#perf016), [PERF017](#perf017), [PERF122](#perf122), [RT007](#rt007), [RT024](#rt024), [RT029](#rt029)
