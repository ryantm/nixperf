# PERF226: Empty-list `zipLists`/`zipListsWith`/`imap0`/`imap1`/`concatImapStrings`/`mutuallyExclusive` invokes pure-Nix closures needlessly {#perf226}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF226` |
| **Slug** | `empty-indexed-and-zip-combinators` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF226]` |

## Overview

Calling `lib.zipLists`, `lib.zipListsWith`, `lib.imap0`, `lib.imap1`, `lib.concatImapStrings`, `lib.concatImapStringsSep`, or `lib.mutuallyExclusive` with a literal empty list `[ ]` executes pure-Nix helper scaffolding only to return `[ ]`, `""`, or `true`.

## Why this is slow

Each call allocates pure-Nix closures and helper thunks before discovering the list is empty — adding **39%–71% extra GC allocations**, **99.6%–99.9% more thunks**, and **67%–80% more function calls**.

## Bad

```nix
lib.zipLists [ ] ys
lib.imap0 (i: x: i + x) [ ]
lib.concatImapStrings (i: x: toString i) [ ]
lib.mutuallyExclusive [ ] ys
```

## Good

```nix
[ ]
[ ]
""
true
```

## How to fix

Run `nixperf lint -fix` or replace directly with `[ ]`, `""`, or `true`.

## Related

[PERF200](#perf200), [PERF213](#perf213), [PERF219](#perf219)
