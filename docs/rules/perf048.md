# PERF048 — `concatMap` returning singleton/optional lists instead of `builtins.map` or `builtins.filter` {#perf048}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF048` (`concat-map-singleton-or-filter`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` (C++ Nix & `iets`) |
| **Suppress** | `# nixperf: ignore[PERF048]` |

## Why it hurts

Using `builtins.concatMap` / `lib.concatMap` when the callback only ever returns a 0- or 1-element list (`x: [ expr ]`, `x: if cond then [ x ] else [ ]`, or `x: lib.optional cond expr`) forces the evaluator to allocate up to `N` tiny temporary lists and then flatten them back into one array.

- **C++ Nix:** `concatMap` evaluates the callback strictly for every element, allocates a separate 1-element list array per kept element (plus curried `lib.optional` closure `Env` frames when using `lib.optional`), and then copies all inner pointers into a newly allocated flattened list. Native `builtins.map` and `builtins.filter` produce the final list directly in C++ without per-element list allocations.
- **`iets`:** Every single throwaway 1-element list and `lib.optional` closure frame stays live in `iets`'s bump-allocated arena until evaluation finishes, amplifying RSS overhead linearly with `N`.

Measured across `n = 5..2000`:
- `concatMap (x: [ expr ])`: **10%–50% fewer GC allocations**, **71%–99.9% fewer thunks**.
- `concatMap (x: lib.optional cond x)`: **36%–96% fewer GC allocations**, **50%–85% fewer thunks**.
- `concatMap (x: lib.optional cond expr)`: **31%–94% fewer GC allocations**, **67%–84% fewer thunks**.

Appears **20 times** across `nixpkgs` with 100% precision.

## Before (slow)

```nix
{
  bumped = builtins.concatMap (x: [ (x + 1) ]) xs;
  positive = builtins.concatMap (x: if x > 0 then [ x ] else [ ]) xs;
  enabled = builtins.concatMap (x: lib.optional x.enable x) services;
  names = builtins.concatMap (x: lib.optional x.enable x.name) services;
}
```

## After (fast)

```nix
{
  bumped = builtins.map (x: x + 1) xs;
  positive = builtins.filter (x: x > 0) xs;
  enabled = builtins.filter (x: x.enable) services;
  names = builtins.map (x: x.name) (builtins.filter (x: x.enable) services);
}
```

## When to ignore / Edge cases

- **Laziness preserved:** In `builtins.map (x: expr) (builtins.filter (x: cond) xs)`, `expr` is still evaluated only for elements where `cond` is `true` — and remains lazy inside the result list until forced, whereas `concatMap` forces the outer list structure strictly.
- **Multi-element branches:** When a branch legitimately returns 2+ items (e.g., `lib.optionals cond [ a b ]`), `concatMap` is the right tool and this rule does not fire. Suppress if needed with `# nixperf: ignore[PERF048]`.

## See also

[PERF008](#perf008), [PERF023](#perf023), [PERF068](#perf068), [PERF075](#perf075), [RT031](#rt031)
