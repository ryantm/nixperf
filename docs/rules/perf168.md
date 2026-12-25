# PERF168: `lib.composeManyExtensions` on 0 or 1 overlay adds pure-Nix `foldr` wrapper overhead {#perf168}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF168` |
| **Slug** | `compose-many-extensions-trivial` |
| **Severity** | `info` |
| **Category** | `nixpkgs` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF168]` |

## Overview

Calling `lib.composeManyExtensions [ ]` or `lib.composeManyExtensions [ f ]` wraps the overlay in pure-Nix `foldr composeExtensions` closures on every fixpoint evaluation.

## Why this is slow

Unwrapping trivial 0- or 1-element `lib.composeManyExtensions` calls eliminates **56%–75% of GC allocations**, **88%–95% of thunks**, and **75%–79% of `Env` frames and Nix calls**.

## Bad

```nix
lib.composeManyExtensions [ myOverlay ]
```

## Good

```nix
myOverlay
```

## How to fix

Run `nixperf lint -fix` or unwrap the single overlay directly.

## Related

[PERF015](#perf015), [PERF069](#perf069)
