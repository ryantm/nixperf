# PERF207 — `lib.showAttrPath` on a constant string list formats the path at eval time {#perf207}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF207` (`static-show-attr-path`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

`lib.showAttrPath` is a pure-Nix helper that maps `lib.strings.escapeNixIdentifier` over every path segment (running `builtins.match` regex checks and keyword lookups on each segment) and joins them with `builtins.concatStringsSep "."`. When the input is a constant list of string literals, the evaluator pays for regex matching, intermediate list construction, closure `Env` frames, and string assembly on every evaluation just to produce a compile-time constant string. Both C++ Nix (Boehm GC churn) and `iets` (non-reclaimed bump-arena bytes) pay for every transient list and string allocated along the way.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` across `n ∈ {50, 500, 2000}`: **-92.8% to -98.2% GC allocations**, **-99.9% to -100.0% thunks**, **-87.5% to -88.1% `Env` frames and function calls**, and **-98.3% to -100.0% lookups**.

## Before (slow)

```nix
{
  optionLabel = lib.showAttrPath [ "services" "nginx" "enable" ];
  quotedLabel = lib.showAttrPath [ "users" "extra-users" "root" ];
}
```

## After (fast)

```nix
{
  optionLabel = "services.nginx.enable";
  quotedLabel = "users.\"extra-users\".root";
}
```

## When to ignore / Edge cases

- **Module/error paths constructed once**: If a module calls `lib.showAttrPath` once on a static error message that is rarely forced (e.g., inside an `assertions` failure message), the runtime cost is zero unless the assertion triggers.
- **Unit tests**: Tests specifically validating `lib.showAttrPath` quoting behavior should suppress with `# nixperf: ignore[PERF207]`.
- Keep `lib.showAttrPath` whenever any path segment is dynamic or parameterized.

## See also

[PERF208](#perf208), [PERF220](#perf220), [RT011](#rt011), [RT016](#rt016)
