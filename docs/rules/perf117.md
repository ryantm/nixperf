# PERF117 — `lib.getAttrs` with a static literal list runs pure-Nix `genAttrs`/`listToAttrs` instead of `inherit` {#perf117}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF117` (`get-attrs-static-list`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF117]` |

## Why it hurts

In Nixpkgs `lib/attrsets.nix`, `lib.getAttrs names attrs` is defined in pure Nix as `genAttrs names (name: attrs.${name})`. Passing a static literal list like `lib.getAttrs [ "name" "version" "src" ] drv` allocates the string list, runs `builtins.map` to build N `{ name; value; }` attrsets with dynamic `attrs.${name}` thunks, and then runs `builtins.listToAttrs` to re-sort and construct the final attrset.

By contrast, `{ inherit (drv) name version src; }` is compiled directly into a single static `ExprAttrs` literal whose keys are sorted once at parse time and whose `drv` reference is shared via one `Env` frame—saving 72%–94% GC allocations, ~40% thunks, 82% `Env` frames, and 91% function calls in C++ Nix, and eliminating all intermediate `{ name; value; }` allocations in `iets`.

## Before (slow)

```nix
lib.getAttrs [ "pname" "version" "src" "meta" ] drv
```

## After (fast)

```nix
{
  inherit (drv)
    pname
    version
    src
    meta
    ;
}
```

## When to ignore / Edge cases

- **Duplicate keys in list**: If a static list repeats a key name, `{ inherit (s) a a; }` would be a duplicate-attribute syntax error; `PERF117` automatically skips lists containing duplicate names.
- **Dynamic or shared key lists**: When `names` is a variable or reused across multiple call sites, `lib.getAttrs names s` (or `builtins.intersectAttrs`) is appropriate and not flagged.
- **Single-attribute inherit inside loops**: Note that for a *single* attribute inside a loop (`lib.getAttrs [ "a" ] s`), `{ a = s.a; }` avoids even the `inherit` frame (see [PERF095](#perf095)). Suppress with `# nixperf: ignore[PERF117]`.

## See also

[PERF035](#perf035), [PERF045](#perf045), [PERF095](#perf095), [RT014](#rt014), [RT016](#rt016)
