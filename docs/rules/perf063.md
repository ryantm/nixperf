# PERF063 — `any (k: elem k list) (attrNames s)` allocates keys and scans in O(n * m) instead of O(m log n) `hasAttr` {#perf063}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF063` (`any-elem-over-attr-names`) |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF063]` |

## Why it hurts

Checking whether any key of attribute set `s` (size `n`) appears in `list` (size `m`) by writing `builtins.any (k: builtins.elem k list) (builtins.attrNames s)` eagerly materializes every key of `s` and performs linear scans across `list`.

- **C++ Nix:** First allocates an `n`-element string list via `builtins.attrNames s` on the Boehm GC heap, then runs `builtins.elem` (an O(`m`) linear scan) for each key — **O(`n * m`)** total comparisons. Inverting the loop to iterate `list` and probe `s` with `builtins.hasAttr k s` allocates **zero** key lists and uses binary search over `s`'s sorted `Bindings` array for **O(`m log n`)** worst-case time while still short-circuiting on the first hit.
- **`iets`:** Avoids allocating the dead `n`-element `attrNames` key list permanently in bump-allocated worker arenas and cuts lookup work from quadratic to `O(m log n)`.

Occurs in `nixpkgs` (e.g., `nextcloud-spreed-signaling.nix` backend validation) with 100% precision.

## Before (slow)

```nix
builtins.any (k: builtins.elem k illegalBackendNames) (builtins.attrNames cfg.backends)
```

## After (fast)

```nix
builtins.any (k: builtins.isString k && builtins.hasAttr k cfg.backends) illegalBackendNames
```

## When to ignore / Edge cases

- **Non-string elements in `list`:** `builtins.hasAttr k s` throws a type error if `k` is not a string, whereas `builtins.elem k list` safely returns `false` when comparing a string key against a non-string list element. That is why the safe rewrite guards with `builtins.isString k &&` (which `nixperf lint -fix` omits only when `list` is a static literal of string elements).
- **Inverted sizes (`m >> n`):** If `s` has only 1–2 keys and `list` has thousands of elements with no match, iterating `attrNames s` still checks `n * m` elements, whereas probing `s` checks `m * log(2)` — still strictly faster (`O(m)` vs `O(n * m)`).
- Suppress rare exceptions with `# nixperf: ignore[PERF063]`.

## See also

[PERF005](#perf005), [PERF009](#perf009), [PERF039](#perf039), [PERF050](#perf050), [RT014](#rt014)
