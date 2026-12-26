# PERF197 — Static `lib.toHexString`/`fromHexString` or zero-count `takeEnd`/`dropEnd` {#perf197}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF197` |
| **Slug** | `static-hex-and-end-slice-trivial` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF197]` |

## Why it hurts

In Nixpkgs, `lib.toHexString` and `lib.fromHexString` are implemented entirely in pure Nix using recursive division/modulo or `stringToCharacters` + `foldl'` digit tables. Calling them on constant literals runs dozens of Nix closures on every evaluation to compute a fixed integer or string. Similarly, `lib.takeEnd 0 xs` and `lib.dropEnd 0 xs` invoke pure-Nix `length`, arithmetic, and `sublist` machinery only to return `[ ]` or `xs`.

- **C++ Nix**: Folding constant hex conversions and simplifying zero-count `takeEnd`/`dropEnd` eliminates **95%–100% of GC allocations**, **99.9%–100% of thunks**, and **90%–100% of `Env` frames and Nix calls**.
- **`iets`**: Removes dead character lists, digit-lookup thunks, and slice scaffolding from worker bump arenas.

## Before (slow)

```nix
{
  hex = lib.toHexString 255;
  num = lib.fromHexString "0xff";
  empty = lib.takeEnd 0 items;
  same = lib.dropEnd 0 items;
}
```

## After (fast)

```nix
{
  hex = "FF";
  num = 255;
  empty = [ ];
  same = items;
}
```

## When to ignore / Edge cases

- **Hex readability in bitmasks / color palettes**: Nix does not have native `0xff` hex integer literals, so writing `lib.fromHexString "0xff"` once at the top level can occasionally improve readability for hardware registers or color constants; in cold one-shot definitions, suppressing with `# nixperf: ignore[PERF197]` (or writing `255 /* 0xff */`) is fine.
- **Strictness on `takeEnd 0 xs`**: `lib.takeEnd 0 xs` forces `xs` to be a list (to compute `length xs`), whereas `[ ]` does not force `xs`.
- **Dynamic arguments**: Only constant integer/hex literals and literal count `0` are matched.

## See also

[PERF173](#perf173), [PERF190](#perf190), [PERF193](#perf193), [PERF200](#perf200)
