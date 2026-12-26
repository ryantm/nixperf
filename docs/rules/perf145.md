# PERF145: `lib.optional`/`optionals`/`optionalAttrs`/`optionalString` with constant `true`/`false` {#perf145}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF145` |
| **Slug** | `optional-const-bool` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF145]` |

## Why it hurts

`lib.optional`, `lib.optionals`, `lib.optionalAttrs`, and `lib.optionalString` are curried two-argument pure-Nix helpers (`cond: value: if cond then ... else ...`). Passing a literal `true` or `false` allocates two closure `Env` frames, thunks for both arguments, and a `lib` attribute lookup on every evaluation just to select a statically known branch — often leaving dead code blocks or no-op wrappers behind in lists and attrset merges.

Folding constant `false` calls directly to `[ ]`, `{ }`, or `""` (and constant `true` calls to `[ x ]` or `x`) eliminates **up to 55% of GC allocations**, **96%–99.9% of thunks**, and **67% of `Env` frames and Nix function calls** in **C++ Nix**. In **`iets`**, eliminating the curried closures avoids permanently retaining dead `Env` frames and discarded branch thunks in bump-allocated worker arenas.

## Before (slow)

```nix
extras = lib.optionalAttrs false { default = mkTester; };
flags = lib.optional true "--enable-lto";
```

## After (fast)

```nix
extras = { };
flags = [ "--enable-lto" ];
```

## When to ignore / Edge cases

- **Intentional dead-code / temporary feature toggles**: In the `nixpkgs` audit, all 3 hits were temporarily disabled code blocks written as `lib.optionalAttrs false { ... }` or `lib.optionalString false "..."`. Note that running `nixperf lint -fix` on a `false` branch **deletes the disabled payload**! If you are intentionally keeping a block disabled as documentation or a quick manual toggle, either comment it out or suppress with `# nixperf: ignore[PERF145]`.
- **Unit tests**: Tests verifying `lib.optional*` behavior itself should be excluded or suppressed.
- **Follow-on simplifications**: Folding to `[ ]` / `{ }` / `""` often exposes trivial `x ++ [ ]` or `a // { }` identities that [PERF076](#perf076) can clean up on the next pass.

## See also

[PERF068](#perf068), [PERF076](#perf076), [PERF114](#perf114), [PERF163](#perf163)
