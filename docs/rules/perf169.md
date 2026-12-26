# PERF169 — Chained `.overrideAttrs` or `.override` calls {#perf169}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF169` |
| **Slug** | `chained-package-override` |
| **Severity** | `warning` |
| **Category** | `nixpkgs` |
| **Auto-fixable** | No (advisory) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF169]` |

## Why it hurts

Every `.overrideAttrs` or `.override` call re-invokes `stdenv.mkDerivation` (and for `.override`, `callPackage` dependency resolution as well), re-running argument splicing, setup hook propagation, `meta` normalization, and `derivationStrict` scaffolding. Chaining `(pkg.overrideAttrs f).overrideAttrs g` or `(pkg.override a).override b` constructs and evaluates a completely throwaway intermediate derivation just to immediately override it again.

- **C++ Nix**: Measured on `pkgs.hello`, chained `.overrideAttrs` incurs **+132% extra GC allocations (~285 KiB per derivation)**, **60% more thunks**, and **62% more `Env` frames and Nix calls**; chained `.override` incurs **+31% extra GC allocations (~144 KiB per derivation)** and **50% more thunks, `Env` frames, and Nix calls**. Multiply that across an overlay or package set and it becomes a major driver of [RT021](#rt021).
- **`iets`**: Every discarded intermediate `mkDerivation` evaluation permanently populates worker bump arenas with hundreds of kilobytes of dead derivation attrsets and thunks, directly worsening peak RSS.

## Before (slow)

```nix
(pkgs.hello.overrideAttrs (old: {
  doCheck = false;
})).overrideAttrs (old: {
  postInstall = (old.postInstall or "") + "\necho done";
})
```

## After (fast)

```nix
pkgs.hello.overrideAttrs (old: {
  doCheck = false;
  postInstall = (old.postInstall or "") + "\necho done";
})
```

## When to ignore / Edge cases

- **Sequential dependencies between overrides**: If the second `.overrideAttrs` reads an attribute modified by the first via `old:` (for example, overriding `src`/`version` in step 1 and letting a language builder like `buildGoModule` or `buildRustPackage` recompute `vendorHash` or `cargoDeps`), merging naively changes semantics; use the `finalAttrs: previousAttrs:` form or preserve the explicit dependency manually.
- **Mixed `.override` + `.overrideAttrs`**: Calling `(pkg.override { ... }).overrideAttrs (old: { ... })` changes `callPackage` inputs and derivation attributes respectively — those cannot be merged into one call and are **not** flagged by `PERF169`.
- **Reusable intermediate packages**: If the intermediate overridden package is bound in `let` and reused elsewhere, sharing it avoids duplication. Suppress intentional chains with `# nixperf: ignore[PERF169]`.

## See also

[PERF015](#perf015), [PERF096](#perf096), [PERF202](#perf202), [RT021](#rt021)
