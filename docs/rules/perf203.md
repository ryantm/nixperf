# PERF203 — `lib.generators.toJSON { } x` wraps `builtins.toJSON` in pure Nix {#perf203}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF203` |
| **Slug** | `generators-to-json-wrapper` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF203]` |

## Why it hurts

In Nixpkgs, `lib.generators.toJSON` is defined as `_: builtins.toJSON` — a curried pure-Nix wrapper whose configuration attrset parameter is completely ignored. Calling `lib.generators.toJSON { } x` performs two attribute lookups (`lib.generators` and `.toJSON`), allocates an empty `{ }` attrset, dispatches a pure-Nix closure, and allocates an `Env` frame just to invoke native C++ `builtins.toJSON x`.

- **C++ Nix**: Calling `builtins.toJSON x` directly eliminates the wrapper lookup, `{ }` allocation, and closure dispatch, cutting **48%–88% of GC allocations**, **99.9%–100% of thunks**, **50%–57% of `Env` frames and Nix calls**, and **75% of lookups** around the call site (found at 14 sites in Nixpkgs).
- **`iets`**: Avoids allocating throwaway `{ }` attrsets and curried wrapper thunks in worker bump arenas.

## Before (slow)

```nix
configText = lib.generators.toJSON { } settings;
```

## After (fast)

```nix
configText = builtins.toJSON settings;
```

## When to ignore / Edge cases

- **Polymorphic generator dispatch**: When passing a generator function as a first-class callback (e.g., `format = lib.generators.toJSON; ... format cfg data` to match the uniform `(attrs -> value -> string)` signature of `lib.generators.toYAML` / `toINI`), `PERF203` does **not** flag it — only direct 2-argument applications `lib.generators.toJSON { } x` are matched.
- **Cold one-shot config files**: For a single top-level NixOS config file, the absolute time saved is tiny, though `builtins.toJSON` is also shorter and more idiomatic. Suppress with `# nixperf: ignore[PERF203]`.

## See also

[PERF076](#perf076), [PERF196](#perf196), [RT016](#rt016), [RT023](#rt023)
