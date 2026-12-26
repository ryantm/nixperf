# PERF230 — Same local data file or directory read/parsed across multiple files in repository {#perf230}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF230` (`cross-file-repeated-data-read`) |
| **Severity** | `info` |
| **Category** | `io` |
| **Auto-fixable** | No (advisory) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

Nix's `fileEvalCache` memoizes `.nix` files loaded via `import ./module.nix`, so importing the same `.nix` file from ten modules evaluates it only once. By contrast, `builtins.readFile`, `builtins.readDir`, `lib.importJSON`, `lib.importTOML`, and `builtins.fromJSON (builtins.readFile ...)` are **not** memoized across call sites or files. Every `.nix` file that reads and parses the same local JSON/TOML/data file pays full filesystem syscalls, JSON/TOML parsing CPU, and heap allocations all over again.

- **C++ Nix**: Duplicates disk I/O, JSON/TOML parsing, and Boehm GC heap trees across every importing module.
- **`iets`**: Every redundant parse writes another full copy of the parsed data into the bump-allocated worker arena with no mid-eval GC, inflating peak RSS proportionally to reader count.
- **Real-world `nixpkgs` audit**: 37 genuine cross-file occurrences (100% precision), such as shared certificates, Python scripts, and `release-data.json` read independently across multiple modules and tests.

## Before (slow)

```nix
# module-a.nix
let versions = builtins.fromJSON (builtins.readFile ./versions.json); in { inherit versions; }
```

```nix
# module-b.nix
let versions = builtins.fromJSON (builtins.readFile ./versions.json); in { inherit versions; }
```

## After (fast)

```nix
# versions.nix — evaluated once and memoized by Nix's `import` cache
builtins.fromJSON (builtins.readFile ./versions.json)
```

```nix
# module-a.nix & module-b.nix
let versions = import ./versions.nix; in { inherit versions; }
```

## When to ignore / Edge cases

- **Disjoint evaluations**: If the files reading the same data file belong to independent NixOS tests, packages, or flake outputs that are never evaluated together in the same `nix eval` invocation, sharing a `.nix` wrapper won't save runtime in single-target builds (suppress with `# nixperf: ignore[PERF230]`).
- **Tiny files (< 1 KiB) read in 2 places**: For a tiny static text snippet, the I/O savings are small; prioritize large JSON/TOML lockfiles (`Cargo.lock`, `package-lock.json`, metadata manifests) or directories read across many modules.

## See also

[PERF065](#perf065), [PERF079](#perf079), [PERF229](#perf229), [PERF241](#perf241), [RT006](#rt006)
