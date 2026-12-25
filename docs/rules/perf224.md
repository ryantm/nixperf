# PERF224: `lib.strings.normalizePath` on a constant string or pure-Nix `foldr`/`foldl` on `[ ]` {#perf224}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF224` |
| **Slug** | `static-normalize-path-and-empty-foldr` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF224]` |

## Overview

Calling `lib.strings.normalizePath` on a constant string literal runs `stringToCharacters` and a pure-Nix character fold at evaluation time, and calling pure-Nix `lib.foldr`/`lib.foldl`/`lib.fold` on `[ ]` allocates closures only to return the initial accumulator.

## Why this is slow

`lib.strings.normalizePath` allocates a per-character string list and invokes a Nix closure on every character (**94.8% extra GC allocations**, **100% more thunks**, **97.5% more calls**). Pure-Nix `lib.foldr`/`lib.foldl` on `[ ]` adds **58.5% extra GC allocations** and **99.9% more thunks**.

## Bad

```nix
lib.strings.normalizePath "/a//b///c/"
lib.foldr (a: b: a + b) 0 [ ]
```

## Good

```nix
"/a/b/c/"
0
```

## How to fix

Run `nixperf lint -fix` or replace with the normalized string literal / initial fold value.

## Related

[PERF026](#perf026), [PERF200](#perf200), [PERF208](#perf208)
