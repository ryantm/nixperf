# PERF168 — Trivial `lib.composeManyExtensions` on 0 or 1 overlay {#perf168}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF168` |
| **Slug** | `compose-many-extensions-trivial` |
| **Severity** | `info` |
| **Category** | `nixpkgs` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF168]` |

## Why it hurts

In Nixpkgs, `lib.composeManyExtensions` folds overlays with `lib.foldr lib.composeExtensions (_: _: { })`. Even when given an empty list `[ ]` or a single overlay `[ myOverlay ]`, it allocates the list, enters `foldr`, and wraps the overlay in `composeExtensions` curried closures (`final: prev: let prev' = ...; in prev' // ...`) that run on every fixpoint evaluation.

- **C++ Nix**: Unwrapping 0- or 1-element calls removes the redundant `foldr` and `composeExtensions` closures plus the vacuous `prev // { }` attrset merge layer, saving **56%–75% of GC allocations**, **88%–95% of thunks**, and **75%–79% of `Env` frames and Nix calls** for overlay dispatch.
- **`iets`**: Avoids allocating extra closure thunks and intermediate fixpoint merge layers in worker bump arenas during Nixpkgs overlay evaluation.

## Before (slow)

```nix
{
  emptyOverlay = lib.composeManyExtensions [ ];
  singleOverlay = lib.composeManyExtensions [ myOverlay ];
}
```

## After (fast)

```nix
{
  emptyOverlay = final: prev: { };
  singleOverlay = myOverlay;
}
```

## When to ignore / Edge cases

- **Growing overlay lists**: If a flake temporarily has only one overlay in `lib.composeManyExtensions [ myOverlay ]` as a placeholder where more overlays will soon be added, the single-site overhead is tiny; keep it and suppress with `# nixperf: ignore[PERF168]` if readability matters more.
- **Dynamic overlay lists**: Only literal 0- or 1-element lists are flagged; computed lists (e.g., `lib.composeManyExtensions overlayList`) are untouched.

## See also

[PERF015](#perf015), [PERF069](#perf069), [RT005](#rt005), [RT016](#rt016)
