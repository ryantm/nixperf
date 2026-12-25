# PERF229: Repeated `fromJSON`/`fromTOML`/`importJSON`/`importTOML` on the same input in one file {#perf229}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF229` |
| **Slug** | `repeated-pure-parse-call-in-file` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF229]` |

## Overview

Calling `builtins.fromJSON`, `builtins.fromTOML`, `lib.importJSON`, or `lib.importTOML` multiple times on the same variable or static path within one file re-parses the entire document and allocates a fresh attrset/list tree on every call.

## Why this is slow

Unlike `import` on `.nix` files, Nix does not memoize `builtins.fromJSON` or `builtins.fromTOML` across distinct call sites — causing **28%+ extra GC allocations** and redundant parsing work proportional to call count.

## Bad

```nix
{
  name = (builtins.fromJSON rawJson).name;
  version = (builtins.fromJSON rawJson).version;
}
```

## Good

```nix
let
  parsed = builtins.fromJSON rawJson;
in
{
  inherit (parsed) name version;
}
```

## How to fix

Bind the parsed document once in a shared `let` binding and select attributes from it.

## Related

[PERF021](#perf021), [PERF065](#perf065), [PERF230](#perf230)
