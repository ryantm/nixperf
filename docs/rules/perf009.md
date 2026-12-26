# PERF009: `elem k (attrNames s)` allocates all keys and scans linearly {#perf009}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF009` |
| **Slug** | `attr-names-elem-lookup` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF009]` |

## Why it hurts

Nix attribute sets store their bindings sorted by interned symbol pointer, so `builtins.hasAttr k s` (or `s ? ${k}`) checks membership via a zero-allocation `O(log n)` binary search directly on `s`. By contrast, `builtins.elem k (builtins.attrNames s)` materializes a brand-new `n`-element list of string values and scans it linearly in `O(n)`:

- **C++ Nix**: Allocates an `O(n)` list and `n` string `Value` wrappers on the Boehm GC heap and compares keys sequentially ([RT014](#rt014)).
- **`iets`**: The throwaway `attrNames` key list permanently occupies bump-arena memory until evaluation finishes ([RT031](#rt031)), compounding the `O(n)` vs `O(log n)` time penalty.

Observed across 6 sites in `nixpkgs` (100% sampled precision; all 6 auto-fixes parse cleanly).

## Before (slow)

```nix
# Allocates every key string into a list and scans linearly: O(n) time & space
builtins.elem key (builtins.attrNames config.services)
```

## After (fast)

```nix
# Zero-allocation O(log n) binary search on the sorted attrset bindings
builtins.hasAttr key config.services

# Equivalent operator syntax when `key` is known to be a string:
config.services ? ${key}
```

## When to ignore / Edge cases

- **Non-string `key` values**: `builtins.elem` is polymorphic — if `key` is an integer, `null`, or attrset, `builtins.elem key (builtins.attrNames s)` returns `false`, whereas `builtins.hasAttr key s` throws a type error. When `key` is not guaranteed to be a string, guard with `builtins.isString key && builtins.hasAttr key s`.
- **Intentional key-list reuse**: If `attrNames s` is already computed for another purpose and searched once, `hasAttr` on `s` is still faster and clearer; suppress rare edge cases with `# nixperf: ignore[PERF009]`.

## See also

[RT014](#rt014), [RT031](#rt031), [PERF005](#perf005), [PERF011](#perf011), [PERF039](#perf039)
