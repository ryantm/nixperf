# PERF141: `if lib.hasPrefix p s then lib.removePrefix p s else s` checks the prefix/suffix twice {#perf141}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF141` |
| **Slug** | `redundant-has-prefix-suffix-before-remove` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF141]` |

## Why it hurts

In Nixpkgs `lib/strings.nix`, both `lib.removePrefix p s` and `lib.removeSuffix suf s` already check whether the prefix or suffix matches and return `s` unchanged when it does not. Guarding the call with `if lib.hasPrefix p s then lib.removePrefix p s else s` executes the entire pure-Nix curried length-check and `builtins.substring` comparison twice whenever the prefix matches, and allocates twice as many closures and `Env` frames along the hot path.

Removing the redundant `if` guard cuts **17%–87% of GC allocations**, **11%–30% of thunks**, and **25%–29% of `Env` frames and Nix function calls** in **C++ Nix**. In **`iets`**, halving the curried pure-Nix closure chain directly cuts bump-arena allocations and reduces thunk-forcing steps.

## Before (slow)

```nix
cleanName = if lib.hasPrefix "pub-" name then lib.removePrefix "pub-" name else name;
stem = if lib.hasSuffix ".nix" file then lib.removeSuffix ".nix" file else file;
```

## After (fast)

```nix
cleanName = lib.removePrefix "pub-" name;
stem = lib.removeSuffix ".nix" file;
```

## When to ignore / Edge cases

- **Different `else` branch**: If the `else` branch returns a value other than `s` (for example, `null`, an error, or a fallback string), the `if` guard is load-bearing and `nixperf` will not flag it.
- **Hot traversal loops**: If `lib.removePrefix` / `lib.removeSuffix` itself runs inside a tight loop with a static literal prefix/suffix, see [PERF189](#perf189) (and [PERF159](#perf159) / [PERF164](#perf164) for prefix/suffix predicates).
- **String context**: `lib.removePrefix` and `lib.removeSuffix` preserve string context on `s` identically whether guarded or unguarded.
- Suppress specific cases with `# nixperf: ignore[PERF141]`.

## See also

[PERF094](#perf094), [PERF114](#perf114), [PERF159](#perf159), [PERF164](#perf164)
