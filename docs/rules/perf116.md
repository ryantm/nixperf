# PERF116 — Nested `lib.mkIf c1 (lib.mkIf c2 body)` allocates extra module merge wrappers {#perf116}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF116` (`nested-mk-if`) |
| **Severity** | `info` |
| **Category** | `nixpkgs` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF116]` |

## Why it hurts

Every `lib.mkIf cond body` allocates an `{ _type = "if"; condition = cond; content = body; }` attrset that NixOS's `lib.modules.pushDownProperties` must unpack and push down into every option attribute inside `body`. Nesting `lib.mkIf c1 (lib.mkIf c2 body)` creates multiple stacked `_type = "if"` wrappers and forces `pushDownProperties` to recurse through each layer separately for every option inside `body`.

Collapsing nested conditions into `lib.mkIf (c1 && c2) body` cuts 6%–7% of GC allocations, 7%–10% of thunks, and ~15% of `Env` frames and lookups inside `evalModules` across both C++ Nix and `iets` (where eliminating extra `pushDownProperties` attrsets also reduces permanent bump-arena retention).

## Before (slow)

```nix
config = lib.mkIf cfg.enable (
  lib.mkIf cfg.tls {
    services.nginx.enable = true;
    security.acme.acceptTerms = true;
  }
);
```

## After (fast)

```nix
config = lib.mkIf (cfg.enable && cfg.tls) {
  services.nginx.enable = true;
  security.acme.acceptTerms = true;
};
```

## When to ignore / Edge cases

- **Short-circuiting preserved**: Because `&&` is short-circuiting in Nix (`c1 && c2` does not evaluate `c2` when `c1` is `false`), `lib.mkIf (c1 && c2) body` preserves the exact laziness of `lib.mkIf c1 (lib.mkIf c2 body)` (including infinite-recursion avoidance when `c2` depends on options enabled by `c1`).
- **Multiple siblings under outer `mkIf`**: This rule only flags *directly* nested `lib.mkIf c1 (lib.mkIf c2 body)`, not a `lib.mkMerge` containing both unconditional and conditionally-guarded sub-blocks under an outer `lib.mkIf`.
- Suppress with `# nixperf: ignore[PERF116]`.

## See also

[PERF070](#perf070), [PERF084](#perf084), [RT026](#rt026)
