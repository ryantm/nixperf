# PERF220 — `lib.escapeShellArg` / `escapeNixIdentifier` / `escapeNixString` on a constant string literal {#perf220}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF220` (`static-escape-shell-arg-and-nix-id`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

`lib.escapeShellArg`, `lib.strings.escapeNixIdentifier`, and `lib.strings.escapeNixString` are implemented in pure Nix using `builtins.replaceStrings`, `builtins.match` (POSIX ERE regex), keyword-list membership checks (`builtins.elem`), and `builtins.toJSON`. Running them on a constant ASCII string literal executes multiple pure-Nix function calls, regex/string scans, and intermediate string allocations on every evaluation—adding Boehm GC churn in C++ Nix and permanent bump-arena allocations in `iets`.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1`: **41%–53% extra GC allocations**, **99.8%–99.9% more thunks**, and **50% more function calls** compared to a precomputed string literal.

## Before (slow)

```nix
{
  arg = lib.escapeShellArg "two words";
  ident = lib.strings.escapeNixIdentifier "hello";
  quoted = lib.strings.escapeNixString "a$b";
}
```

## After (fast)

```nix
{
  arg = "'two words'";
  ident = "hello";
  quoted = "\"a\\$b\"";
}
```

## When to ignore / Edge cases

- **`lib.escapeShellArg` version compatibility**: Simple shell-safe ASCII tokens (`[[:alnum:],._+:@%/-]+`) are intentionally skipped by the rule because older and newer Nixpkgs versions differ on whether safe tokens are wrapped in single quotes.
- **Readability / double-escaping**: For strings containing complex embedded quotes or backslashes, calling `lib.escapeShellArg` once outside a loop can be clearer than manually nested escapes—suppress with `# nixperf: ignore[PERF220]`.
- **Unit tests**: In `nixpkgs`, half of all occurrences (4/8) are in `lib/tests/misc.nix` unit-testing the escaping functions themselves; suppress in tests.

## See also

[PERF182](#perf182), [PERF204](#perf204), [PERF207](#perf207), [RT011](#rt011)
