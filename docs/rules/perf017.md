# PERF017: Potential Import From Derivation (IFD) {#perf017}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF017` |
| **Slug** | `import-from-derivation` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-Fixable** | No (manual refactor) |
| **Suppress** | `# nixperf: ignore[PERF017]` |

## Overview

Reading or importing from a derivation (`readFile`, `readDir`, `import`, `pathExists` on `runCommand`/`writeText`/`mkDerivation`/`fetchurl`) pauses evaluation to run a build.

## Why this is slow

Import From Derivation forces Nix to realize a derivation before evaluation can continue. This serializes evaluation, blocks `nix flake check` in restricted environments, and turns millisecond evaluations into multi-second or multi-minute waits.

**Evaluation impact:** 10x–1000x evaluation latency spikes; confirmed dynamically by [RT007](#rt007).

## Bad

```nix
builtins.fromJSON (
  builtins.readFile (pkgs.runCommand "gen" { } "echo '{}' > $out")
)
```

## Good

```nix
builtins.fromJSON (builtins.readFile ./generated.json)
```

## How to fix

Compute metadata purely in Nix, commit generated lock/metadata files to the repo, or move file inspection to build time inside the derivation's builder script.

## Caveats

If IFD is unavoidable and explicitly allowed in your project, suppress with `# nixperf: ignore[PERF017]`.

## Related

[RT007](#rt007), [PERF021](#perf021)
