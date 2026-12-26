# PERF017: Potential Import From Derivation (IFD) {#perf017}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF017` |
| **Slug** | `import-from-derivation` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | No (manual refactor) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF017]` |

## Why it hurts

Reading or importing a derivation output during evaluation (`builtins.readFile`, `builtins.readDir`, `builtins.pathExists`, or `import` applied to `runCommand`, `writeText`, `mkDerivation`, or `fetchurl`) triggers **Import From Derivation (IFD)**:

- **C++ Nix**: Pauses the entire evaluator to realize the derivation via the Nix daemon before evaluation can resume — turning millisecond evaluations into multi-second or multi-minute stalls, blocking `nix flake check` in restricted mode (`allow-import-from-derivation = false`), and preventing evaluation-time parallelism ([RT007](#rt007)).
- **`iets`**: Breaks parallel thunk scheduling by blocking worker threads on synchronous external build realization, negating multi-core evaluation speedups.

Observed across 6 sites in `nixpkgs` (100% sampled precision).

## Before (slow)

```nix
# Forces Nix to build `gen` synchronously during evaluation before continuing
builtins.fromJSON (
  builtins.readFile (pkgs.runCommand "gen" { } "echo '{\"ok\":true}' > $out")
)
```

## After (fast)

```nix
# Read static committed metadata purely at evaluation time
builtins.fromJSON (builtins.readFile ./generated.json)
```

When generation depends on build tools, either commit the generated lock/metadata file to version control (checked in CI), compute the structure purely in Nix, or move file inspection into the downstream derivation's build script.

## When to ignore / Edge cases

- **Deliberate IFD workflows**: Some language ecosystems (e.g., `cabal2nix` or custom codegen in private repos with `allow-import-from-derivation = true`) accept IFD as an explicit trade-off; suppress intentional sites with `# nixperf: ignore[PERF017]`.
- **Non-IFD store paths**: Reading a static source file copied via `./foo.json` or flake input paths is *not* IFD — only reading outputs of derivations that require building triggers IFD.

## See also

[RT007](#rt007), [PERF021](#perf021), [PERF236](#perf236)
