# PERF116: Nested `lib.mkIf c1 (lib.mkIf c2 body)` allocates extra module merge wrappers {#perf116}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF116` |
| **Slug** | `nested-mk-if` |
| **Severity** | `info` |
| **Category** | `nixpkgs` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF116]` |

## Overview

Nesting `lib.mkIf c1 (lib.mkIf c2 body)` allocates an extra `{ _type = "if"; condition = ...; content = ...; }` attrset and forces `lib.modules.pushDownProperties` to walk an extra wrapper layer during NixOS/Home Manager module evaluation.

## Why this is slow

Combining nested conditions into `lib.mkIf (c1 && c2) body` preserves short-circuit evaluation (`c2` is never evaluated when `c1` is `false`) while reducing `evalModules` allocations by **6%–7%**, thunks by **7%–10%**, and `Env` frames and lookups by **~15%**.

## Bad

```nix
lib.mkIf cfg.enable (lib.mkIf cfg.tls {
  services.nginx.enable = true;
})
```

## Good

```nix
lib.mkIf (cfg.enable && cfg.tls) {
  services.nginx.enable = true;
}
```

## How to fix

Combine adjacent `lib.mkIf` conditions with `&&`. Run `nixperf lint -fix` to collapse nested `mkIf` calls automatically.

## Related

[PERF084](#perf084), [PERF070](#perf070)
