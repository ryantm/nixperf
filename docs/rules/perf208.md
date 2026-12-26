# PERF208 — `builtins.baseNameOf` / `builtins.dirOf` on a constant path string {#perf208}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF208` (`static-base-name-and-dir-of`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

Calling `builtins.baseNameOf` or `builtins.dirOf` on a constant string literal containing `/` dispatches a C++ primop, scans the string for the final separator, and allocates a fresh substring on every evaluation—even though the result is completely known at write time. Inside loops or repeatedly invoked helper functions, this adds avoidable lookup, thunk, and string-allocation overhead on both C++ Nix (Boehm GC) and `iets` (bump-arena allocations that persist until exit).

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` across `n ∈ {50, 500, 2000}`: **-43.0% to -90.2% GC allocations** and **-98.0% to -100.0% lookups**.

## Before (slow)

```nix
{
  file = builtins.baseNameOf "/etc/nixos/configuration.nix";
  dir = builtins.dirOf "/etc/nixos/configuration.nix";
}
```

## After (fast)

```nix
{
  file = "configuration.nix";
  dir = "/etc/nixos";
}
```

## When to ignore / Edge cases

- **Nix path values vs. strings**: This rule applies only to plain string literals, not Nix path literals like `./foo/bar.nix` (where `baseNameOf` / `dirOf` operate on filesystem paths and `dirOf` returns a path value, whereas string inputs return strings).
- **Readability / shared constants**: If a constant path string is defined once as a `let` binding and reused for both its full path and its `dirOf`/`baseNameOf` outside a loop, keeping `baseNameOf pathVar` avoids duplicating the literal; suppress with `# nixperf: ignore[PERF208]`.
- **Unit tests**: Suppress in tests that specifically check `builtins.baseNameOf` / `builtins.dirOf` edge cases (trailing slashes, root `"/"`).

## See also

[PERF207](#perf207), [PERF224](#perf224), [RT023](#rt023)
