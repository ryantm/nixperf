# PERF021: Constant-path I/O or import inside lambda body {#perf021}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF021` |
| **Slug** | `loop-invariant-io-in-lambda` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-Fixable** | No (manual refactor) |
| **Suppress** | `# nixperf: ignore[PERF021]` |

## Overview

Calling `readFile`, `fromJSON`, `fromTOML`, `readDir`, or `import` on a constant path inside a lambda re-executes on every invocation because Nix performs no loop-invariant hoisting.

## Why this is slow

Nix does not automatically hoist constant expressions out of functions. Putting `builtins.fromJSON (builtins.readFile ./data.json)` inside a `map` callback reads and parses the JSON file from scratch on every single element.

**Evaluation impact:** Repeated disk reads, JSON/TOML parsing, and memory allocation on every function call; triggers [RT006](#rt006).

## Bad

```nix
builtins.map (k: (builtins.fromJSON (builtins.readFile ./data.json)).${k}) keys
```

## Good

```nix
let
  data = builtins.fromJSON (builtins.readFile ./data.json);
in
builtins.map (k: data.${k}) keys
```

## How to fix

Hoist the constant `readFile`/`fromJSON`/`fromTOML`/`readDir`/`import` expression into a `let` binding outside the lambda.

## Caveats

If the function is rarely called and you intentionally want to avoid reading the file unless the function is invoked, suppress with `# nixperf: ignore[PERF021]`.

## Related

[PERF020](#perf020), [RT006](#rt006)
