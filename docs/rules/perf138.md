# PERF138: `lib.concatLines (map (x: "...") xs)` runs two `map` passes instead of single-pass `builtins.concatStringsSep ""` {#perf138}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF138` |
| **Slug** | `concat-lines-of-map-string` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF138]` |

## Overview

`lib.concatLines` appends `"\n"` to every element via an extra pass before concatenating, so `lib.concatLines (map (x: "...") xs)` allocates two intermediate string lists.

## Why this is slow

Embedding `\n` directly at the end of the string literal inside a single `builtins.map` and joining with `builtins.concatStringsSep ""` eliminates the second list allocation and `lib.concatLines` wrapper — cutting **16%–23% of GC allocations** across all input sizes while preserving `""` on empty lists.

## Bad

```nix
lib.concatLines (builtins.map (host: "kdc = ${host}:88") cfg.backupServers)
```

## Good

```nix
builtins.concatStringsSep "" (builtins.map (host: "kdc = ${host}:88\n") cfg.backupServers)
```

## How to fix

Run `nixperf lint -fix` or embed `\n` in the mapped string literal and pass directly to `builtins.concatStringsSep ""`.

## Related

[PERF003](#perf003), [PERF049](#perf049), [PERF099](#perf099)
