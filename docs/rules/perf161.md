# PERF161: Adjacent `lib.optionalString` static literals with the same condition concatenate extra strings {#perf161}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF161` |
| **Slug** | `chained-same-cond-optional-string-lit` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | iets-amplified (C++ Nix & iets) |
| **Suppress** | `# nixperf: ignore[PERF161]` |

## Why it hurts

Chaining `lib.optionalString cond "a\n" + lib.optionalString cond "b\n"` with the same condition `cond` evaluates `cond` repeatedly, looks up and dispatches curried pure-Nix `lib.optionalString` (allocating two `Env` frames per call) for each segment, and allocates an intermediate heap string buffer via `+` on every step.

Combining adjacent static string payloads under a single `lib.optionalString cond "a\nb\n"` evaluates `cond` once, invokes `optionalString` once, and returns the pre-joined static string directly with zero runtime `+` concatenation. In **C++ Nix**, this cuts **26%–63% of GC allocations**, **38%–40% of `Env` frames and Nix calls**, and **49%–50% of lookups**. In **`iets`**, the savings are amplified because bump-allocated worker arenas never reclaim the intermediate `+` string buffers or extra `Env` frames mid-evaluation.

## Before (slow)

```nix
extraConfig =
  lib.optionalString cfg.enable "a\n"
  + lib.optionalString cfg.enable "b\n";
```

## After (fast)

```nix
extraConfig = lib.optionalString cfg.enable "a\nb\n";
```

## When to ignore / Edge cases

- **Indented multi-line strings (`''...''`)**: Indented strings strip common leading indentation and process `''` escape sequences (`''$`, `'''`, `''\n`). When merging `''...''` blocks manually (for example, shell hooks in `postInstall` / `preConfigure`), keep them as a single indented `''...''` block so indentation and shell readability stay clean.
- **Inline comments**: When adjacent `optionalString` arms carry comments explaining each stanza, preserve those comments inside or above the merged string.
- **Constant `true`/`false` conditions**: Handled separately by [PERF145](#perf145). For long chains of *different* conditions, prefer `lib.concatStrings [ ... ]` or string interpolation (see [PERF105](#perf105)).
- Suppress specific cases with `# nixperf: ignore[PERF161]`.

## See also

[PERF105](#perf105), [PERF145](#perf145), [PERF149](#perf149), [PERF155](#perf155)
