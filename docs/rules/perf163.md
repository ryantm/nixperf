# PERF163: Constant-boolean `lib.mkIf true` or dead `lib.mkIf false` branch in `lib.mkMerge` {#perf163}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF163` |
| **Slug** | `mk-if-const-bool` |
| **Severity** | `info` |
| **Category** | `nixos` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF163]` |

## Why it hurts

In the NixOS module system (`lib.evalModules`), `lib.mkIf cond content` allocates a `{ _type = "if"; condition = cond; content = content; }` wrapper attrset. During `dischargeProperties` / `pushDownProperties`, `evalModules` recursively walks every `_type = "if"` and `_type = "merge"` node, forces `condition`, propagates priorities, and rebuilds definition lists. Leaving constant `lib.mkIf true body` wrappers or dead `lib.mkIf false ...` branches inside `lib.mkMerge` forces `evalModules` to allocate, traverse, and discard module AST nodes on every NixOS evaluation.

Unwrapping `lib.mkIf true body` to `body` and pruning `lib.mkIf false ...` from `lib.mkMerge` cuts **11%–34% of GC allocations**, **8%–28% of thunks**, **16%–30% of `Env` frames**, and **18%–32% of Nix function calls** inside `evalModules` in **C++ Nix**. In **`iets`**, trimming unnecessary module-merge nodes reduces permanent bump-arena RSS and simplifies the parallel thunk graph during NixOS evaluation.

## Before (slow)

```nix
config = lib.mkMerge [
  (lib.mkIf false { services.foo.enable = true; })
  (lib.mkIf true { services.bar.enable = true; })
];
```

## After (fast)

```nix
config = {
  services.bar.enable = true;
};
```

## When to ignore / Edge cases

- **Module-system unit tests**: In the `nixpkgs` audit, all 15 hits were inside `lib/tests/` directly unit-testing `lib.mkIf true` / `lib.mkIf false` and `evalModules` behavior — applying auto-fix there breaks those tests! Exclude `lib/tests/` in `.nixperf.toml` or suppress with `# nixperf: ignore[PERF163]`.
- **Intentional disabled toggles**: Pruning `lib.mkIf false { ... }` inside `lib.mkMerge` deletes the disabled configuration block. If you keep `lib.mkIf false` temporarily while debugging a module, comment it out or suppress `PERF163`.
- **Standalone `lib.mkIf false`**: A bare `config = lib.mkIf false ...` outside `lib.mkMerge` is intentionally *not* rewritten to `{ }`, because for non-attrset option types (like lists or strings) `mkIf false` produces zero definitions whereas `{ }` would be a type error.

## See also

[PERF084](#perf084), [PERF116](#perf116), [PERF145](#perf145)
