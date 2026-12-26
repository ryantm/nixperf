# PERF061 — `lib.mergeAttrsList` on a 1–3 element literal list adds pure-Nix divide-and-conquer overhead over `//` {#perf061}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF061` (`merge-attrs-list-small-literal`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF061]` |

## Why it hurts

`lib.mergeAttrsList` exists to turn O(N^2) linear `//` folds over *many* attribute sets into O(N log N) balanced binary merges. When given a tiny static 1–3 element list literal (`[ a ]`, `[ a b ]`, or `[ a b c ]`), its pure-Nix divide-and-conquer scaffolding costs far more than direct native `//`.

- **C++ Nix:** Calling `lib.mergeAttrsList [ a b ]` allocates the 2-element list, evaluates `builtins.length`, dispatches recursive pure-Nix `mergeSlice` thunks and closure `Env` frames, indexes via `builtins.elemAt`, and only then invokes C++ `//`. Direct `a // b` (or `a // b // c`) compiles straight to `ExprOpUpdate` with zero intermediate thunks or list allocations.
- **`iets`:** Eliminates the literal list, recursive `mergeSlice` thunks, and closure frames from bump-allocated worker arenas while keeping the exact same merge work.

Measured across `n = 5..500` calls: **48%–89% fewer GC allocations** and **98%–99.9% fewer thunks**. Occurs 4 times in `nixpkgs` with 100% precision.

## Before (slow)

```nix
{
  merged2 = lib.mergeAttrsList [ baseConfig extraConfig ];
  merged3 = lib.mergeAttrsList [ defaults hostOverrides localOverrides ];
}
```

## After (fast)

```nix
{
  merged2 = baseConfig // extraConfig;
  merged3 = defaults // hostOverrides // localOverrides;
}
```

## When to ignore / Edge cases

- **Semantic equivalence:** `//` is left-associative and right-biased (`(a // b) // c`), matching `lib.mergeAttrsList [ a b c ]` identically (and `lib.mergeAttrsList [ a ]` equals `a`).
- **4+ or dynamic lists:** Keep `lib.mergeAttrsList` whenever the list has 4+ elements or is computed dynamically (e.g., `lib.mergeAttrsList (map mkEntry items)`), where its divide-and-conquer tree prevents [PERF002](#perf002) quadratic copying.
- **Formatting preference:** If a 3-element list is intentionally structured as a list because elements are frequently added/removed or generated conditionally, suppress with `# nixperf: ignore[PERF061]`.

## See also

[PERF002](#perf002), [PERF096](#perf096), [RT001](#rt001), [RT016](#rt016)
