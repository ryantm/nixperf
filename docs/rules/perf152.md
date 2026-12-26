# PERF152: `lib.replicate n x` invokes a pure-Nix wrapper around `builtins.genList` {#perf152}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF152` |
| **Slug** | `lib-replicate-over-genlist` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF152]` |

## Why it hurts

In Nixpkgs `lib/lists.nix`, `lib.replicate` is a one-line curried pure-Nix wrapper: `n: elem: builtins.genList (_: elem) n`. Calling `lib.replicate n x` directly pays a `lib` attribute lookup, two curried `Env` frame allocations, and argument thunks before delegating straight to C++ `builtins.genList`.

Calling `builtins.genList (_: x) n` directly eliminates the wrapper closures and lookup. In **C++ Nix**, this cuts **7%–96% of GC allocations**, **99.8% of wrapper thunks**, and **33% of `Env` frames and Nix function calls**. In **`iets`**, removing the outer curried `Env` frames avoids permanently retaining them in bump-allocated worker arenas.

## Before (slow)

```nix
padding = lib.replicate n "x";
```

## After (fast)

```nix
padding = builtins.genList (_: "x") n;
```

## When to ignore / Edge cases

- **Local shadowing of `replicate`**: Some Nix files (for example, `nixos/modules/services/networking/strongswan-swanctl/param-lib.nix` in `nixpkgs`) define a local `replicate` helper that returns a concatenated **string** rather than a list! Always ensure an unqualified `replicate` actually resolves to `lib.replicate` before rewriting to `builtins.genList`.
- **Laziness of `x`**: In both `lib.replicate n x` and `builtins.genList (_: x) n`, the expression `x` is evaluated lazily per element (or shared if bound in a `let` outside the `genList`). If `x` is an expensive computation whose value is identical across all `n` elements, bind `let v = x; in builtins.genList (_: v) n` so `x` is computed at most once!
- **Readability in cold paths**: As an `info` rule, suppress with `# nixperf: ignore[PERF152]` if you prefer the named helper outside hot loops.

## See also

[PERF012](#perf012), [PERF098](#perf098), [PERF120](#perf120)
