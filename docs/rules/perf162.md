# PERF162: `lib.intersperse` or `lib.reverseList` on a small literal list runs pure-Nix `genList` {#perf162}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF162` |
| **Slug** | `lib-intersperse-and-reverse-literal` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF162]` |

## Why it hurts

Both `lib.intersperse sep list` and `lib.reverseList list` are implemented in Nixpkgs via pure-Nix `builtins.genList` with per-element index arithmetic (`builtins.elemAt list (l - i - 1)` for `reverseList`, and modulo/division branching for `intersperse`). Calling either function on a small literal list (`<= 8` elements) allocates `Env` frames, closures, and N (or 2N - 1) index-calculation thunks at evaluation time to construct a list whose exact element order is already statically known.

Writing the interleaved or reversed literal list directly eliminates **76%–96% of GC allocations**, **99.9%–100% of thunks**, and **83% of `Env` frames and Nix function calls** in **C++ Nix**. In **`iets`**, eliminating the `genList` closure and per-element `elemAt` thunks keeps bump-allocated worker arenas smaller and removes thunk-forcing work.

## Before (slow)

```nix
separated = lib.intersperse "," [ a b c ];
reversed = lib.reverseList [ "first" "second" "third" ];
```

## After (fast)

```nix
separated = [ a "," b "," c ];
reversed = [ "third" "second" "first" ];
```

## When to ignore / Edge cases

- **Expensive separator in `lib.intersperse`**: Expanding `lib.intersperse sep [ a b c ]` repeats `sep` N - 1 times. `nixperf` only flags lists of 3+ elements when `sep` is a cheap atomic literal, variable, or simple attribute selection — never duplicate an expensive function call without binding `let s = ...; in`.
- **Larger lists (`> 8` elements)**: `nixperf` skips lists longer than 8 elements so code remains maintainable.
- **Combining with `concatStrings`**: If you wrote `lib.concatStrings (lib.intersperse sep xs)` on a dynamic list, use `builtins.concatStringsSep sep xs` instead (see [PERF049](#perf049)).
- Suppress specific cases with `# nixperf: ignore[PERF162]`.

## See also

[PERF042](#perf042), [PERF049](#perf049), [PERF076](#perf076), [PERF158](#perf158)
