# PERF205 — Static `lib.versionOlder` or `lib.versionAtLeast` on constant numeric versions {#perf205}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF205` |
| **Slug** | `static-version-compare` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF205]` |

## Why it hurts

In Nixpkgs, `lib.versionOlder a b` (`builtins.compareVersions a b < 0`) and `lib.versionAtLeast a b` (`!versionOlder a b`) invoke curried pure-Nix wrappers, allocate `Env` frames and thunks, and run `builtins.compareVersions` to split and compare version components. When both arguments are constant dot-numeric version literals (e.g., `"2.10.0"` and `"2.2.0"`), the result is a compile-time constant boolean (`true` or `false`).

- **C++ Nix**: Folding constant comparisons directly to `true` or `false` eliminates the pure-Nix wrappers and `compareVersions` primop call, saving **69%–97% of GC allocations**, **99.8% of thunks**, and **67%–69% of `Env` frames and Nix calls** (and lets dead `if true then ... else ...` branches be simplified further!).
- **`iets`**: Removes dead wrapper thunks and version-comparison nodes from worker bump arenas.

## Before (slow)

```nix
{
  isModern = lib.versionAtLeast "2.10.0" "2.2.0";
  isLegacy = lib.versionOlder "2.10.0" "2.2.0";
}
```

## After (fast)

```nix
{
  isModern = true;
  isLegacy = false;
}
```

## When to ignore / Edge cases

- **Dynamic package versions**: Real-world version guards such as `lib.versionAtLeast pkgs.gcc.version "13.0"` or `lib.versionOlder version "2.0"` have a dynamic variable argument and are never flagged.
- **Pre-release / non-numeric suffixes**: `PERF205` conservatively matches only pure dot-separated numeric version literals (e.g., `"2.10.0"`) so pre-release suffixes like `"1.0-rc1"` or `"1.0pre"` are never mis-compared.
- **Unit tests**: Suppress with `# nixperf: ignore[PERF205]` in tests validating `lib.versionOlder` / `lib.versionAtLeast`.

## See also

[PERF179](#perf179), [PERF193](#perf193), [PERF194](#perf194), [RT022](#rt022)
