# PERF189 — Static or empty-affix `removePrefix`/`removeSuffix`/`hasPrefix`/`hasSuffix`/`hasInfix` {#perf189}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF189` |
| **Slug** | `static-remove-prefix-suffix` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF189]` |

## Why it hurts

In Nixpkgs, `lib.removePrefix`, `lib.removeSuffix`, `lib.hasPrefix`, `lib.hasSuffix`, and `lib.hasInfix` are pure-Nix helpers built on `builtins.stringLength`, `builtins.substring`, or `builtins.match` + `lib.escapeRegex`. Calling `lib.removePrefix "" s` or `lib.removeSuffix "" s` runs string-length checks and closures for a guaranteed no-op, and calling any of these five helpers on two constant string literals allocates pure-Nix closures, `Env` frames, and temporary substrings on every evaluation to compute a compile-time constant.

- **C++ Nix**: Simplifying empty-affix removals to `s` and folding constant-literal calls directly to their string/boolean literals cuts **89%–98% of GC allocations**, **99.9%–100% of thunks**, and **67%–81% of `Env` frames and Nix calls**.
- **`iets`**: Removes dead pure-Nix helper closures and temporary string slices from worker bump arenas.

## Before (slow)

```nix
{
  stem = lib.removeSuffix ".nix" "default.nix";
  isNix = lib.hasSuffix ".nix" "default.nix";
  unchanged = lib.removePrefix "" pkgName;
}
```

## After (fast)

```nix
{
  stem = "default";
  isNix = true;
  unchanged = pkgName;
}
```

## When to ignore / Edge cases

- **Type validation on empty-affix removal**: `lib.removePrefix "" x` checks that `x` is coercible to a string, whereas plain `x` returns `x` untouched; if `x` is already a string (the normal case), they are identical.
- **Dynamic arguments in loops**: When the needle is static and the target is a dynamic loop variable, `PERF189` does not apply — see [PERF159](#perf159), [PERF164](#perf164), and [PERF165](#perf165) instead.
- **Unit tests**: Suppress with `# nixperf: ignore[PERF189]` when testing `lib.strings` helpers on literal inputs.

## See also

[PERF159](#perf159), [PERF164](#perf164), [PERF165](#perf165), [PERF173](#perf173), [PERF182](#perf182)
