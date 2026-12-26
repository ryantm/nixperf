# PERF175 — Complementary `optionalAttrs`/`optionals`/`optionalString` pair {#perf175}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF175` |
| **Slug** | `complementary-optional-pair` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF175]` |

## Why it hurts

Combining complementary branches such as `lib.optionalAttrs c a // lib.optionalAttrs (!c) b`, `lib.optionals c a ++ lib.optionals (!c) b`, or `lib.optionalString c a + lib.optionalString (!c) b` calls two curried pure-Nix helper functions, evaluates `c` twice (including a negation `!c`), materializes an empty `{ }`, `[ ]`, or `""` on the false branch, and runs a binary merge/concatenation (`//`, `++`, or `+`) — all where a single native `if c then a else b` evaluates `c` once and returns the chosen branch with zero copies.

- **C++ Nix**: Eliminates two pure-Nix curried function calls, `Env` frames, the vacuous empty container, and the `//`/`++`/`+` copy, cutting **54%–99% of GC allocations**, **100% of thunks**, **80%–81% of `Env` frames and Nix calls**, and **99%–100% of lookups**.
- **`iets` (amplified)**: Because `iets` bump-allocates without mid-eval GC, the extra attrset/list copy created by `a // { }` or `a ++ [ ]` permanently doubles memory usage for that container in worker arenas ([RT031](#rt031)).

In Nixpkgs, this anti-pattern occurs across **139 sites** (most commonly inside package flag lists and NixOS module attrset merges).

## Before (slow)

```nix
{
  flags = lib.optionals stdenv.hostPlatform.isLinux [ "--linux" ]
    ++ lib.optionals (!stdenv.hostPlatform.isLinux) [ "--portable" ];
  mode = lib.optionalString debug "debug" + lib.optionalString (!debug) "release";
}
```

## After (fast)

```nix
{
  flags = if stdenv.hostPlatform.isLinux then [ "--linux" ] else [ "--portable" ];
  mode = if debug then "debug" else "release";
}
```

## When to ignore / Edge cases

- **Type validation on untaken branch**: `lib.optionals c a ++ [ ]` forces `a` to be a list only when `c` is true, and `if c then a else b` behaves identically when both branches have the expected type (note: `a // { }` does check that `a` is an attrset, whereas `if c then a else b` returns `a` directly without an extra type check if `a` is somehow invalid).
- **Flipped order (`!c` first)**: `lib.optionals (!c) b ++ lib.optionals c a` is safely reoriented to `if c then a else b`.
- **Non-adjacent complementary branches**: In long `++` or `//` chains with unrelated operands between `c` and `!c`, reordering could change list order or attribute override precedence, so `PERF175` only merges adjacent complementary pairs. Suppress with `# nixperf: ignore[PERF175]`.

## See also

[PERF149](#perf149), [PERF155](#perf155), [PERF161](#perf161), [RT001](#rt001), [RT002](#rt002), [RT031](#rt031)
