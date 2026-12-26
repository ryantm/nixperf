# PERF191 — Static-argument build flag helpers (`lib.cmakeBool`, `lib.mesonBool`, etc.) {#perf191}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF191` |
| **Slug** | `static-build-flag-helper` |
| **Severity** | `info` |
| **Category** | `nixpkgs` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF191]` |

## Why it hurts

Nixpkgs build-flag helpers — `lib.cmakeBool`, `lib.cmakeFeature`, `lib.mesonBool`, `lib.mesonEnable`, `lib.mesonOption`, `lib.enableFeature`, `lib.enableFeatureAs`, `lib.withFeature`, and `lib.withFeatureAs` — are pure-Nix curried functions that run type assertions (`assert builtins.isBool ...`), attribute lookups on `lib`, closure allocations, and string interpolation on every evaluation. When all arguments are constant literals (e.g., `lib.cmakeBool "BUILD_TESTING" false`), every package evaluation repeats that pure-Nix work to produce the exact same constant string.

- **C++ Nix**: Folding constant calls to their resulting flag literal eliminates **79%–99% of GC allocations**, **99.8%–100% of thunks**, **67%–86% of `Env` frames and Nix calls**, and **98%–100% of lookups** per flag.
- **`iets`**: Removes thousands of tiny curried assertion thunks and temporary `Env` frames from bump-allocated worker arenas when evaluating large package sets.

In Nixpkgs, this is one of the highest-volume `info` findings (**3,680 sites** across `cmakeBool`, `cmakeFeature`, `enableFeature`, `mesonBool`, `mesonEnable`, `mesonOption`, etc.).

## Before (slow)

```nix
cmakeFlags = [
  (lib.cmakeBool "BUILD_TESTING" false)
  (lib.cmakeFeature "CMAKE_BUILD_TYPE" "Release")
];
```

## After (fast)

```nix
cmakeFlags = [
  "-DBUILD_TESTING:BOOL=FALSE"
  "-DCMAKE_BUILD_TYPE:STRING=Release"
];
```

## When to ignore / Edge cases

- **Nixpkgs style preference**: Many Nixpkgs maintainers deliberately prefer `lib.cmakeBool "FOO" false` / `lib.mesonBool "bar" true` over raw `"-DFOO:BOOL=FALSE"` strings for uniformity, typo resistance, and grepability — especially in cold package expressions evaluated once. That is why `PERF191` is `info` severity (not enabled in `--preset recommended` or `--preset minimal`).
- **Dynamic booleans/options**: Calls with non-constant flags (like `lib.cmakeBool "WITH_GUI" withGui`) are never flagged and remain the idiomatic choice.
- **Suppressing**: Use `--preset recommended` to focus on higher-impact rules, or suppress individual blocks with `# nixperf: ignore[PERF191]`.

## See also

[PERF173](#perf173), [PERF196](#perf196), [PERF204](#perf204), [RT016](#rt016)
