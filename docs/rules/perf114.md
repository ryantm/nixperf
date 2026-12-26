# PERF114 — Redundant non-empty guard in `lib.optionals`/`optionalString`/`optionalAttrs` {#perf114}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF114` (`redundant-nonempty-optional-guard`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF114]` |

## Why it hurts

`lib.optionals`, `lib.optionalString`, and `lib.optionalAttrs` are curried two-argument pure-Nix functions (`cond: body: if cond then body else ...`). Wrapping an expression that **already** evaluates to the empty value when its input is empty—such as `lib.optionals (xs != [ ]) (map f xs)`, `lib.optionalString (xs != [ ]) (concatStringsSep sep xs)`, `lib.optionalString (s != "") s`, or `lib.optionalAttrs (a != { }) a`—adds a redundant equality comparison, two closure `Env` frames, and extra `if`/thunk overhead on every evaluation.

Removing the redundant guard lets the native builtin handle empty inputs directly in O(1), cutting 31%–73% of GC allocations, 94%–99.9% of thunks, and 50%–67% of closure `Env` frames in C++ Nix, and eliminating dead wrapper closures in `iets`.

## Before (slow)

```nix
lib.optionals (cfg.extraArgs != [ ]) (map (arg: "--opt=${arg}") cfg.extraArgs)
```

## After (fast)

```nix
map (arg: "--opt=${arg}") cfg.extraArgs
```

## When to ignore / Edge cases

- **Prefix/suffix added when non-empty**: Guards like `lib.optionalString (xs != [ ]) ("--flags=" + concatStringsSep "," xs)` are **not** redundant because the prefix `"--flags="` would otherwise remain on empty input; `PERF114` only flags bodies whose empty-input result is provably `[]`, `""`, or `{}`.
- **Laziness of `f` or `sep`**: `map f []` does not call `f`, and `concatStringsSep sep []` does not force elements, though `builtins.concatStringsSep sep []` does force `sep` to verify it is a string (whereas `optionalString (xs != [])` leaves `sep` unevaluated when `xs == []`). If `sep` could throw when `xs == []`, keep the guard and suppress with `# nixperf: ignore[PERF114]`.

## See also

[PERF068](#perf068), [PERF076](#perf076), [RT016](#rt016)
