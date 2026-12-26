# PERF179 — Static `lib.versions.major`/`minor`/`patch`/`majorMinor` on constant strings {#perf179}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF179` |
| **Slug** | `static-lib-versions-fold` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF179]` |

## Why it hurts

In Nixpkgs, `lib.versions.major`, `minor`, `patch`, and `majorMinor` are pure-Nix helpers that call `builtins.splitVersion` (allocating a list of version component strings), then run `builtins.elemAt` or `lib.take` + `builtins.concatStringsSep "."`. When applied to a static dotted-numeric version literal like `"12.4.1"`, the evaluator repeats all of that splitting, list allocation, and joining on every evaluation for a constant result.

- **C++ Nix**: Folding to the constant component string literal eliminates the `splitVersion` list allocation, pure-Nix closures, and string-join buffer, saving **98%–99% of GC allocations**, **99.9%–100% of thunks**, and **100% of `Env` frames and Nix calls**.
- **`iets`**: Keeps dead `splitVersion` component lists and pure-Nix helper thunks out of bump-allocated worker arenas.

## Before (slow)

```nix
{
  major = lib.versions.major "12.4.1";
  series = lib.versions.majorMinor "12.4.1";
}
```

## After (fast)

```nix
{
  major = "12";
  series = "12.4";
}
```

## When to ignore / Edge cases

- **Dynamic `version` variable (single source of truth)**: In package definitions (`let version = "12.4.1"; in ... lib.versions.majorMinor version`), `version` is an identifier — not a literal — so `PERF179` does **not** flag it! Keep deriving `majorMinor` from a `version` binding rather than duplicating version numbers manually.
- **Unit tests**: Suppress with `# nixperf: ignore[PERF179]` in tests that specifically exercise `lib.versions.*` on literal strings.

## See also

[PERF143](#perf143), [PERF158](#perf158), [PERF173](#perf173), [PERF193](#perf193), [PERF205](#perf205)
