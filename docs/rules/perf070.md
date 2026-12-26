# PERF070 — `lib.types.attrsOf` on package sets or nested attrsets strictly evaluates every attribute {#perf070}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF070` (`strict-attrs-of-in-module-option`) |
| **Severity** | `info` |
| **Category** | `nixpkgs` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF070]` |

## Why it hurts

In `nixpkgs/lib/types.nix`, `lib.types.attrsOf elemType` runs strict `merge` and type checking across **every** entry in the attribute set as soon as *any single key* of that option is accessed during `lib.evalModules`.

- **C++ Nix:** When `elemType` is `lib.types.package` or a nested `types.attrsOf` / `types.submodule`, reading one attribute forces module merging, type checks, and derivation instantiation (`derivationStrict`, [RT021](#rt021)) across hundreds of completely unrelated entries, inflating thunk counts, Boehm GC heap, and module merge overhead ([RT026](#rt026)). Switching to `lib.types.lazyAttrsOf` defers merging and type-checking each attribute value until that specific key is demanded.
- **`iets`:** Eagerly evaluating unused package derivations and submodules fills bump-allocated worker arenas with large derivation attrsets and module-merge thunks that are never referenced by the final build closure.

Measured in `lib.evalModules` across `n = 5..500` entries (accessing one key): **35%–60% fewer GC allocations** and **40%–76% fewer thunks**. Appears **109 times** across `nixpkgs` NixOS modules.

## Before (slow)

```nix
{
  options.myService.plugins = lib.mkOption {
    type = lib.types.attrsOf lib.types.package;
    default = { };
  };
}
```

## After (fast)

```nix
{
  options.myService.plugins = lib.mkOption {
    type = lib.types.lazyAttrsOf lib.types.package;
    default = { };
  };
}
```

## When to ignore / Edge cases

- **Conditional key removal (`mkIf false`):** `lib.types.lazyAttrsOf` cannot filter out keys whose entire definition is `lib.mkIf false ...` from `builtins.attrNames config.<opt>` (the key remains present and throws if accessed), whereas strict `types.attrsOf` evaluates `mkIf` conditions upfront so disabled keys disappear from `attrNames`. Keep `types.attrsOf` if modules rely on `mkIf false` to conditionally omit entries from `attrNames`/`attrValues`.
- **Small options where all entries are always forced:** If the consumer unconditionally iterates all entries (e.g., `mapAttrsToList` over a 3-entry option), `lazyAttrsOf` provides little benefit. Suppress with `# nixperf: ignore[PERF070]`.

## See also

[PERF082](#perf082), [PERF084](#perf084), [RT021](#rt021), [RT026](#rt026)
