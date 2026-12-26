# PERF098 — `lib.forEach xs f` wraps `builtins.map` in a pure-Nix curried closure {#perf098}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF098` (`lib-foreach-over-map`) |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF098]` |

## Why it hurts

In Nixpkgs `lib/lists.nix`, `lib.forEach` is defined in pure Nix as `xs: f: map f xs`. Every call incurs an attrset lookup on `lib` (unless inherited), two curried lambda applications, and two `Env` frame allocations solely to swap argument order before calling native `builtins.map`.

Inside hot loops or recursive library helpers, replacing `lib.forEach xs f` with `builtins.map f xs` eliminates 22%–99.9% of wrapper allocations and closure `Env` frames in both C++ Nix and `iets`—and unlocks downstream fusion rules (such as `concatMap` and `any`/`all` deforestation) that match `builtins.map`.

## Before (slow)

```nix
lib.forEach items (x: x.name)
```

## After (fast)

```nix
builtins.map (x: x.name) items
```

## When to ignore / Edge cases

- **Shadowed local `forEach` helpers**: In Nixpkgs (~12.5% of bare `forEach` occurrences, e.g. `nsd.nix` or `dwarf-fortress/wrapper`), a local `let forEach = ...;` shadows `lib.forEach` with a different signature or return type (such as `concatMapStrings` or `mapAttrsToList`). Never rewrite a locally defined `forEach` into `builtins.map`!
- **Readability on multi-line blocks**: For cold, top-level, once-evaluated NixOS config blocks with large multi-line lambdas, `lib.forEach xs (x: ...)` can read more naturally by keeping the list name at the top. Suppress with `# nixperf: ignore[PERF098]`.

## See also

[PERF023](#perf023), [PERF062](#perf062), [PERF094](#perf094), [PERF120](#perf120), [RT016](#rt016)
