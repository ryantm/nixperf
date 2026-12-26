# PERF104 — Inline attrset dispatch `{ a = ...; b = ...; }.${x}` inside a lambda/loop allocates a fresh attrset per call {#perf104}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF104` (`inline-attrset-dispatch-in-lambda`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF104]` |

## Why it hurts

Nix does not perform constant hoisting or escape analysis on attrset literals inside lambdas. Writing `{ a = 1; b = 2; c = 3; }.${x}` inside a loop callback or frequently-called function allocates a fresh `Bindings` array and a thunk for every attribute on **every single invocation**, performs a dynamic lookup (`nrLookups`), and immediately discards the entire attrset.

In C++ Nix, this causes 35%–72% extra Boehm GC allocations and ~50% more attribute lookups; in `iets`, every discarded dispatch attrset remains allocated in the bump arena for the rest of evaluation. Hoisting constant tables to an outer `let` binding constructs the attrset once; when branch values depend on lambda arguments, an `if`/`else if` chain avoids attrset allocation altogether.

## Before (slow)

```nix
builtins.map (
  arch:
  {
    x86_64 = "amd64";
    aarch64 = "arm64";
    i686 = "386";
  }.${arch}
) architectures
```

## After (fast)

```nix
let
  goArchMap = {
    x86_64 = "amd64";
    aarch64 = "arm64";
    i686 = "386";
  };
in
builtins.map (arch: goArchMap.${arch}) architectures
```

## When to ignore / Edge cases

- **Once-evaluated top-level package lambdas**: In Nixpkgs (~61% of raw hits), `{ ... }.${stdenv.hostPlatform.system}` appears inside a package file's top-level `{ stdenv, ... }:` or `finalAttrs:` function that runs only once per derivation, where the overhead is negligible and inline dispatch is concise.
- **Branch bodies capturing lambda parameters**: If branch expressions reference the lambda's parameter (so the table cannot be hoisted outside), use `if x == "a" then ... else if ...` for small 2–5 branch tables, or hoist a table of functions `{ a = arg: ...; b = arg: ...; }`.
- Suppress on cold one-shot lambdas with `# nixperf: ignore[PERF104]`.

## See also

[PERF086](#perf086), [PERF112](#perf112), [RT008](#rt008), [RT018](#rt018)
