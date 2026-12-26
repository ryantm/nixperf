# PERF119 — `lib.replaceString` wraps `builtins.replaceStrings` in a pure-Nix curried closure {#perf119}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF119` (`lib-replace-string-over-builtins`) |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF119]` |

## Why it hurts

In Nixpkgs `lib/strings.nix`, `lib.replaceString from to s` is defined in pure Nix as `from: to: builtins.replaceStrings [ from ] [ to ]`. Every call allocates curried closure `Env` frames and constructs two temporary singleton lists `[ from ]` and `[ to ]` on every invocation—and chaining two `lib.replaceString` calls scans and allocates an intermediate string between passes.

Calling `builtins.replaceStrings [ from ] [ to ] s` directly—and fusing disjoint chained calls into `builtins.replaceStrings [ a c ] [ b d ] s`—cuts 42%–93% of GC allocations and 67%–80% of `Env` frames and function calls in C++ Nix, while avoiding dead intermediate closures and strings in `iets`'s bump arenas.

## Before (slow)

```nix
lib.replaceString "." "_" (lib.replaceString "-" "_" pkgName)
```

## After (fast)

```nix
builtins.replaceStrings [ "-" "." ] [ "_" "_" ] pkgName
```

## When to ignore / Edge cases

- **Partial application (`map (lib.replaceString "-" "_") xs`)**: When partially applied once outside a loop, `lib.replaceString "-" "_"` evaluates `[ "-" ]` and `[ "_" ]` only once (though `builtins.replaceStrings [ "-" ] [ "_" ]` is still slightly faster and avoids `lib`). `PERF119` only flags saturated 3-argument calls.
- **Dependent chained replacements**: `builtins.replaceStrings [ a c ] [ b d ] s` performs a single simultaneous pass, whereas `replaceString c d (replaceString a b s)` replaces `c` inside the output of replacing `a -> b`. `PERF119` only fuses chains when the static patterns and replacements are provably non-overlapping.
- Suppress with `# nixperf: ignore[PERF119]`.

## See also

[PERF024](#perf024), [PERF124](#perf124), [RT016](#rt016), [RT023](#rt023)
