# PERF185 — Dynamic literal path list in `attrByPath`/`hasAttrByPath`/`getAttrFromPath`/`setAttrByPath` {#perf185}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF185` |
| **Slug** | `attr-path-dynamic-literal-list` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF185]` |

## Why it hurts

Passing a literal list containing dynamic segments — such as `[ host.desktop ]` or `[ key "enable" ]` — to `lib.attrByPath`, `lib.hasAttrByPath`, `lib.getAttrFromPath`, or `lib.setAttrByPath` allocates the path list, calls a recursive pure-Nix helper (`attrByPath` loops with `elemAt` / `length` and `builtins.isAttrs`), and allocates per-segment closures and `Env` frames — even though Nix natively supports `${...}` dynamic segments directly in `.`, `or`, `?`, and `{ ... = ...; }` syntax.

- **C++ Nix**: Native dynamic attribute selection (`s.${k} or def`, `s ? ${k}.sub`, `s.${k}`, `{ ${k}.sub = v; }`) executes directly inside C++ `ExprSelect` / `ExprOpHasAttr` / `ExprAttrs` with zero list allocation and zero pure-Nix recursion, cutting **30%–99% of GC allocations**, **84%–100% of thunks**, and **80%–93% of `Env` frames and Nix calls**.
- **`iets`**: Compiles directly to native attrset select/has-attr/build IR ops instead of recursive thunk graphs and dead path-list allocations in worker bump arenas.

In Nixpkgs, this appears across 15 sites (commonly in NixOS modules and desktop/service dispatchers).

## Before (slow)

```nix
{
  desktop = lib.attrByPath [ host.desktop ] null compositors;
  hasSub = lib.hasAttrByPath [ key "enable" ] config;
  nested = lib.setAttrByPath [ key "port" ] 8080;
}
```

## After (fast)

```nix
{
  desktop = compositors.${host.desktop} or null;
  hasSub = config ? ${key}.enable;
  nested = { ${key}.port = 8080; };
}
```

## When to ignore / Edge cases

- **Dynamic `null` segments in `setAttrByPath`**: In Nix, `{ ${null} = v; }` omits the attribute and evaluates to `{ }`, whereas `lib.setAttrByPath [ null ] v` throws a type error. `PERF185` skips literal `null` segments; if a dynamic variable `k` might evaluate to `null` and you rely on an error being thrown, suppress with `# nixperf: ignore[PERF185]`.
- **Non-attrset intermediate values**: Both `configs.${a}.${b} or def` and `lib.attrByPath [ a b ] def configs` fall back to `def` when `configs.${a}` is not an attrset.
- **All-static path lists**: Lists with only static strings (e.g., `[ "a" "b" ]`) are covered by [PERF045](#perf045).

## See also

[PERF045](#perf045), [PERF112](#perf112), [PERF142](#perf142), [RT008](#rt008), [RT016](#rt016)
