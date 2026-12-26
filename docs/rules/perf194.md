# PERF194 — Static `lib.getName` or `lib.getVersion` on a constant string {#perf194}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF194` |
| **Slug** | `static-drv-name-version-parse` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF194]` |

## Why it hurts

`lib.getName` and `lib.getVersion` are pure-Nix wrappers that test `builtins.isString`, call `builtins.parseDrvName` (which allocates a `{ name; version; }` attrset and two newly split strings), and select `.name` or `.version`. When applied to a constant string literal like `"foo-1.2.3"`, the evaluator allocates the temporary attrset and runs `parseDrvName` on every evaluation just to extract a statically known constant substring.

- **C++ Nix**: Replacing the call with the constant string literal eliminates the pure-Nix wrapper, `builtins.parseDrvName` primop call, and temporary `{ name; version; }` attrset, cutting **89%–98% of GC allocations**, **99.8% of thunks**, **67%–69% of `Env` frames and Nix calls**, and **99%–100% of lookups**.
- **`iets`**: Keeps throwaway `parseDrvName` result attrsets and wrapper thunks out of bump-allocated worker arenas.

## Before (slow)

```nix
{
  pname = lib.getName "foo-1.2.3";
  ver = lib.getVersion "foo-1.2.3";
}
```

## After (fast)

```nix
{
  pname = "foo";
  ver = "1.2.3";
}
```

## When to ignore / Edge cases

- **Derivations and dynamic strings**: Calling `lib.getVersion pkgs.openssl` or `lib.getName drv` on a derivation or variable is completely normal and is never flagged by `PERF194`.
- **Non-digit version boundaries**: Nix's `builtins.parseDrvName` splits at the first `-` followed by any non-ASCII-letter; `PERF194` conservatively only auto-folds strings where the split character is an ASCII digit (or there is no version suffix), ensuring exact parity with C++ Nix.
- **Unit tests**: Suppress with `# nixperf: ignore[PERF194]` when explicitly testing `lib.getName` / `lib.getVersion`.

## See also

[PERF173](#perf173), [PERF179](#perf179), [PERF193](#perf193), [PERF205](#perf205)
