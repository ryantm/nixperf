# PERF045 — `attrByPath`/`hasAttrByPath`/`getAttrFromPath`/`setAttrByPath` with a static literal path {#perf045}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF045` (`static-attr-path-helper`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF045]` |

## Why it hurts

`lib.attrByPath`, `lib.hasAttrByPath`, `lib.getAttrFromPath`, and `lib.setAttrByPath` are implemented in pure Nix as recursive functions over the path list: at every segment they allocate `head`/`tail` (or index stepping) thunks, check `builtins.isAttrs`, and call `builtins.hasAttr`/`builtins.getAttr`.

- **C++ Nix:** Native syntax (`s.a.b or default`, `s ? a.b`, `s.a.b`, `{ a.b = v; }`) compiles to a single `ExprSelect` / `ExprOpHasAttr` / `ExprAttrs` AST node whose attribute symbols are interned once at parse time, avoiding all list allocation, dynamic symbol lookups, and recursive closure `Env` frames.
- **`iets`:** Compiles static attribute paths directly into compact IR instructions instead of executing recursive thunk graphs that leave dead intermediate list slices in worker bump arenas.

Measured across `n = 5..500`: **76%–98% fewer GC allocations** and **97%–99.9% fewer thunks** for `attrByPath`/`hasAttrByPath`/`getAttrFromPath` (**44%–82% fewer GC allocations** and **75%–90% fewer thunks** for `setAttrByPath`). Appears **78 times** across `nixpkgs` with 100% precision.

## Before (slow)

```nix
{
  enabled = lib.attrByPath [ "services" "foo" "enable" ] false config;
  hasDarwin = lib.hasAttrByPath [ "environment" "darwinConfig" ] options;
  pgEnabled = lib.getAttrFromPath [ "services" "pgbouncer" "enable" ] config;
  snippet = lib.setAttrByPath [ "services" "foo" "port" ] 8080;
}
```

## After (fast)

```nix
{
  enabled = config.services.foo.enable or false;
  hasDarwin = options ? environment.darwinConfig;
  pgEnabled = config.services.pgbouncer.enable;
  snippet = { services.foo.port = 8080; };
}
```

## When to ignore / Edge cases

- **Non-attrset safety:** Both `lib.attrByPath` / `s.a.b or default` and `lib.hasAttrByPath` / `s ? a.b` handle non-attrset roots or intermediate values (such as `null`) identically by returning `default` / `false`.
- **Special characters & keywords:** `nixperf lint -fix` automatically quotes segments containing dots, spaces, or Nix keywords (e.g., `s."foo.bar"."or"`) and adds parentheses around complex targets or defaults.
- **Dynamic paths:** When the path list is a variable or contains interpolated strings, the `lib.*ByPath` helpers are required and this rule does not fire. Suppress if needed with `# nixperf: ignore[PERF045]`.

## See also

[PERF009](#perf009), [PERF029](#perf029), [RT008](#rt008), [RT016](#rt016)
