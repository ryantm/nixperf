# PERF062 — `lib.imap0` / `lib.imap1` ignores the index parameter instead of using `builtins.map` {#perf062}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF062` (`imap-unused-index`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF062]` |

## Why it hurts

`lib.imap0 f list` and `lib.imap1 f list` are pure-Nix wrappers implemented on top of `builtins.genList` and `builtins.elemAt`:

```nix
builtins.genList (ind: f ind (builtins.elemAt list ind)) (builtins.length list)
```

When the callback ignores the index parameter (`_`), every element still pays the full indexing and currying tax.

- **C++ Nix:** For every element, `imap0`/`imap1` allocates a `genList` thunk, an integer index value (plus `ind + 1` addition for `imap1`), a bounds-checked `builtins.elemAt` call, and a 2-argument curried closure application `Env`. Native `builtins.map (v: body) list` iterates the contiguous `Value*` array directly in C++ with single-argument thunks and zero `elemAt` dispatch (`RT027`).
- **`iets`:** Eliminates the `genList` wrapper thunks, index arithmetic, and extra curried closure frames from bump-allocated worker arenas, and gives `iets`'s parallel thunk graph simpler 1-arg map nodes.

Measured across `n = 5..2000`: **40%–95% fewer GC allocations** and **95%–99.9% fewer thunks**. Occurs in `nixpkgs` (e.g., ClickHouse NixOS tests).

## Before (slow)

```nix
lib.imap0 (_: item: item.name) items
```

## After (fast)

```nix
builtins.map (item: item.name) items
```

## When to ignore / Edge cases

- **Semantic equivalence:** `builtins.map (v: body) xs` produces the identical list with identical element laziness whenever the index argument is unused.
- **Library tests:** Unit tests explicitly testing `lib.imap0`, `lib.imap1`, or `lib.ifilter0` (such as `lib/tests/misc.nix` in `nixpkgs`) intentionally pass dummy callbacks; suppress with `# nixperf: ignore[PERF062]`.

## See also

[PERF012](#perf012), [PERF040](#perf040), [PERF046](#perf046), [RT027](#rt027)
