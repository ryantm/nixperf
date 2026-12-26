# PERF144: `lib.toList` on a literal list or provably non-list literal adds unnecessary pure-Nix branching {#perf144}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF144` |
| **Slug** | `lib-to-list-known-type` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF144]` |

## Why it hurts

`lib.toList` is a pure-Nix helper defined as `x: if builtins.isList x then x else [ x ]`. When its argument is already statically known from the AST to be a list literal (`[ ... ]`) or a provably non-list literal (an attribute set `{ ... }`, string `"..."`, integer, float, or path `./...`), calling `lib.toList` pays an attribute lookup on `lib`, an `Env` frame allocation, a closure call, a thunk for `x`, and a runtime `builtins.isList` check whose outcome is known at parse time.

In **C++ Nix**, unwrapping `lib.toList [ ... ]` to `[ ... ]` or `lib.toList lit` to `[ lit ]` eliminates **up to 36% of GC allocations** and **50% of thunks, `Env` frames, and Nix function calls**. In **`iets`**, constructing the list literal directly avoids allocating a dead `Env` frame and argument thunk in the bump arena.

## Before (slow)

```nix
entries = lib.toList { name = "watchlist"; path = file; };
flags = lib.toList [ "--verbose" "--strict" ];
```

## After (fast)

```nix
entries = [ { name = "watchlist"; path = file; } ];
flags = [ "--verbose" "--strict" ];
```

## When to ignore / Edge cases

- **Polymorphic inputs**: When the argument is a variable, attribute selection, or function call that might evaluate to either a list or a scalar at runtime (for example, a user-supplied module option `cfg.extraHosts`), `lib.toList` is genuinely needed and `nixperf` does not flag it.
- **Formatting / macro-like consistency**: As an `info` rule, if a generated or templated expression intentionally wraps literals uniformly with `lib.toList`, suppress it with `# nixperf: ignore[PERF144]`.

## See also

[PERF076](#perf076), [PERF120](#perf120), [PERF145](#perf145)
