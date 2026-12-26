# PERF003: Quadratic string concatenation inside fold {#perf003}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF003` |
| **Slug** | `quadratic-string-concat` |
| **Severity** | `error` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF003]` |

## Why it hurts

Nix strings are immutable flat byte buffers paired with an optional string-context set (tracking derivation dependencies). Each `acc + piece` or `"${acc}${piece}"` allocates a fresh buffer of size `len(acc) + len(piece)`, copies both halves byte-for-byte, and merges their string contexts:

- **C++ Nix**: Folding across `n` segments performs `O(n²)` byte copies and repeated string-context set merges, inflating Boehm GC heap traffic and collection pauses ([RT003](#rt003)).
- **`iets`**: Bump-allocated worker arenas never reclaim intermediate prefix strings during evaluation, so `O(n²)` cumulative bytes remain allocated in RSS until exit ([RT031](#rt031)).

Observed across 6 sites in `nixpkgs` (100% sampled precision).

## Before (slow)

```nix
# Reallocates and copies the entire growing string on every step: O(n^2)
builtins.foldl' (acc: x: acc + x + "\n") "" lines
```

## After (fast)

```nix
# Computes total byte length once in C++ / iets and copies each segment once: O(n)
builtins.concatStringsSep "\n" lines

# When transforming each element before joining:
builtins.concatStringsSep "\n" (builtins.map (x: "${x.key}=${x.val}") entries)
```

Note: `builtins.foldl' (acc: x: acc + x + "\n") "" lines` appends a trailing `"\n"`, whereas `concatStringsSep "\n" lines` places `"\n"` only *between* elements; use `lib.concatMapStrings (x: "${x}\n") lines` or append `"\n"` when the trailing newline matters.

## When to ignore / Edge cases

- **String context preservation**: If replacing a character-by-character fold with `builtins.split` + `builtins.concatStringsSep`, note that `builtins.split` strips string context — restore it via `lib.strings.addContextFrom orig result` if store paths are embedded.
- **Tiny fixed lists**: Folding 2–4 short strings has negligible cost; suppress intentional cases with `# nixperf: ignore[PERF003]`.

## See also

[RT003](#rt003), [RT023](#rt023), [RT031](#rt031), [PERF024](#perf024), [PERF237](#perf237)
