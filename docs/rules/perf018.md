# PERF018: Nested or wide `with` scope degrades lookup performance and GC {#perf018}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF018` |
| **Slug** | `expensive-with-scope` |
| **Severity** | `warning` |
| **Category** | `scope` |
| **Auto-fixable** | No (manual refactor) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF018]` |

## Why it hurts

Lexical bindings (`let`, function arguments) are resolved statically at parse time to `O(1)` `Env` array slot offsets. Identifiers resolved via `with` cannot be statically indexed and instead walk the dynamic `with` chain at runtime:

- **C++ Nix**: Every dynamic identifier forces an attrset lookup across each enclosing `with` scope (`nrLookups`, surfacing as [RT008](#rt008) / [RT018](#rt018)), and every lambda defined inside `with pkgs;` retains a pointer to the entire `pkgs` attrset in its `Env` frame, pinning it in Boehm GC memory ([RT016](#rt016)).
- **`iets`**: Dynamic `with` chains block static variable resolution in the IR compiler and force runtime attrset lookups on every thunk evaluation.

## Before (slow)

```nix
# Nested wide `with` scopes force dynamic lookups and pin `pkgs` + `lib` in closures
with pkgs;
with lib;
{
  packages = [ hello git ];
  mkHelper = x: mkIf x.enable { name = hello.pname; };
}
```

## After (fast)

```nix
# Static O(1) lexical bindings via `inherit` or explicit qualification
let
  inherit (pkgs) hello git;
  inherit (lib) mkIf;
in
{
  packages = [ hello git ];
  mkHelper = x: mkIf x.enable { name = hello.pname; };
}
```

## When to ignore / Edge cases

- **Tiny leaf literal lists**: Short, lambda-free leaf expressions like `with lib.licenses; [ mit asl20 ]` or `with lib.maintainers; [ alice ]` do not capture lambdas and are idiomatic across `nixpkgs` (representing the majority of `with` occurrences in `nixpkgs`). Avoid wide file-level `with` or `with` wrapping lambdas/loops; suppress tiny leaf lists with `# nixperf: ignore[PERF018]` if needed.
- **Shadowing subtlety**: Lexical `let`/argument bindings shadow `with` bindings in Nix, whereas `inherit` makes shadowing and missing attributes explicit at the binding site.

## See also

[RT008](#rt008), [RT016](#rt016), [RT018](#rt018), [PERF019](#perf019), [PERF235](#perf235)
