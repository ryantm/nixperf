# PERF201 — `concatStringsSep` or `concatStrings` on a single-element string list {#perf201}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF201` |
| **Slug** | `singleton-string-concat-strings-sep` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF201]` |

## Why it hurts

Passing a single-element list containing a string literal or interpolated string (`builtins.concatStringsSep "," [ "item-${name}" ]` or `lib.concatStrings [ "header" ]`) allocates a 1-element `Value*` list array, wraps the string expression in a thunk, looks up and invokes the `concatStringsSep` / `concatStrings` primop, and copies the string buffer — even though a 1-element join never inserts any separator.

- **C++ Nix**: Using the string expression directly removes the singleton list allocation and primop dispatch, cutting **30%–47% of GC allocations** and **99%–100% of thunks and lookups** when executed inside loops or repeated module evaluations.
- **`iets`**: Avoids allocating dead 1-element list arrays and redundant string-concatenation primop nodes in worker bump arenas.

## Before (slow)

```nix
{
  csv = builtins.concatStringsSep "," [ "item-${name}" ];
  joined = lib.concatStrings [ "prefix-${value}" ];
}
```

## After (fast)

```nix
{
  csv = "item-${name}";
  joined = "prefix-${value}";
}
```

## When to ignore / Edge cases

- **Non-string elements**: `builtins.concatStringsSep "," [ drv ]` coerces a path or derivation to a string; `PERF201` only matches when the single element is already a string literal or `"..."` / `''...''` string expression, so string type and derivation context are preserved identically.
- **Lists expected to grow**: In NixOS modules where `concatStringsSep "\n" [ ... ]` currently holds one config block with commented-out future lines, keeping the list structure for easy diffs is reasonable in cold code — suppress with `# nixperf: ignore[PERF201]`.

## See also

[PERF099](#perf099), [PERF177](#perf177), [PERF188](#perf188), [RT023](#rt023)
