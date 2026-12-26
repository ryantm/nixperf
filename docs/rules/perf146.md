# PERF146: `lib.stringToCharacters` on a static ASCII string allocates `genList` + N `substring` thunks {#perf146}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF146` |
| **Slug** | `static-string-to-characters` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF146]` |

## Why it hurts

`lib.stringToCharacters s` is implemented in Nixpkgs as `builtins.genList (i: builtins.substring i 1 s) (builtins.stringLength s)`. Calling it on a constant ASCII string literal evaluates `stringLength`, allocates a `genList` closure and `Env` frame, and creates N separate `builtins.substring` thunks — each producing a heap-allocated 1-byte string — on every evaluation, even though the output list is completely static.

Writing the literal character list `[ "0" "1" ... ]` directly lets the Nix parser construct the static list once with zero runtime `genList` or `substring` thunks. In **C++ Nix**, this cuts **77%–96% of GC allocations**, **96%–99.9% of thunks**, and **92% of `Env` frames and Nix function calls**. In **`iets`**, eliminating the `genList` closure and N `substring` thunks avoids permanently parking those temporary frames in bump-allocated worker arenas.

## Before (slow)

```nix
hexDigits = lib.stringToCharacters "0123456789abcdef";
```

## After (fast)

```nix
hexDigits = [ "0" "1" "2" "3" "4" "5" "6" "7" "8" "9" "a" "b" "c" "d" "e" "f" ];
```

## When to ignore / Edge cases

- **Multi-byte UTF-8 and long strings**: `nixperf` intentionally restricts this rule to pure ASCII strings of at most 128 bytes. Non-ASCII strings are skipped because `builtins.substring` slices raw bytes rather than Unicode code points, and very long strings would hurt source readability.
- **Escape sequences**: Strings containing Nix escape sequences (`\"`, `\\`, `\n`, `\t`) represent single characters (`"`, `\`, newline, tab), not two characters. When rewriting manually, split the *evaluated* characters rather than raw source bytes.
- **`builtins.length (lib.stringToCharacters s)`**: This collapses directly to `builtins.stringLength s` under [PERF076](#perf076) rather than expanding a character list.
- Suppress specific cases (such as compact character-set tables evaluated once) with `# nixperf: ignore[PERF146]`.

## See also

[PERF076](#perf076), [PERF124](#perf124), [PERF143](#perf143)
