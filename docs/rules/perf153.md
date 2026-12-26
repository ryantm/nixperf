# PERF153: Fully applied `lib.flip f a b` allocates 3 curried closures just to swap arguments {#perf153}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF153` |
| **Slug** | `lib-flip-full-application` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF153]` |

## Why it hurts

`lib.flip` is defined in Nixpkgs as a three-argument curried pure-Nix combinator: `f: a: b: f b a`. Whenever all three arguments are already present at the call site — most commonly `lib.flip builtins.map xs (x: ...)` or `lib.flip lib.mapAttrs attrs (k: v: ...)` (112 hits across `nixpkgs`) — Nix must look up `lib.flip`, allocate three nested curried closure `Env` frames, and allocate thunks for `f`, `a`, and `b` just to call `f b a`. Worse, wrapping a builtin in `lib.flip` can hide the underlying `map`/`mapAttrs`/`foldl'` call from downstream static optimizations.

In **C++ Nix**, applying `f b a` directly cuts **41%–99% of GC allocations**, **99.8%–100% of wrapper thunks**, and **50% of `Env` frames, Nix calls, and lookups** inside loops. In **`iets`**, eliminating the three-layer curried closure chain avoids permanent bump-arena waste and shortens the thunk evaluation graph.

## Before (slow)

```nix
incremented = lib.flip builtins.map xs (x: x + 1);
```

## After (fast)

```nix
incremented = builtins.map (x: x + 1) xs;
```

## When to ignore / Edge cases

- **Partial application**: Passing `lib.flip f` or `lib.flip f a` as a higher-order function value (fewer than 3 arguments) is legitimate and is not flagged.
- **Idiomatic Nixpkgs readability**: `lib.flip lib.mapAttrs pkgs (name: pkg: ...)` is a widely used Nixpkgs convention for placing a large multi-line lambda last after a short data argument. Outside hot loops (where `PERF153` fires once per module/package), this is an `info`-level trade-off between readability and micro-overhead — suppress with `# nixperf: ignore[PERF153]` or disable `PERF153` in `.nixperf.toml` if your codebase standardizes on `lib.flip` for multi-line blocks.
- **Extra arguments (`4+` args)**: `lib.flip f a b c` is safely rewritten to `f b a c`, preserving exact application order.

## See also

[PERF098](#perf098), [PERF154](#perf154)
