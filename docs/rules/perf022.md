# PERF022: `mkDerivation rec { ... }` instead of `finalAttrs:` fixed-point {#perf022}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF022` |
| **Slug** | `mkderivation-rec` |
| **Severity** | `info` |
| **Category** | `nixpkgs` |
| **Auto-fixable** | No (manual refactor) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF022]` |

## Why it hurts

Passing `rec { ... }` to `stdenv.mkDerivation` (or `buildPythonPackage`, `buildGoModule`, etc.) creates an eager recursive lexical scope that locks sibling references to pre-override values:

- **C++ Nix**: Allocates an extra recursive `Env` frame (`envs.bytes`, [RT016](#rt016)) closing over every derivation attribute, and forces overrides via `overrideAttrs` to duplicate/re-specify dependent attributes (`src`, `cmakeFlags`, `meta.changelog`) because `rec` captured the old `version` statically.
- **`iets`**: Allocates the same unnecessary recursive `Env` frame and thunk wrappers in worker bump arenas across thousands of package derivations.

The single most frequent advisory pattern in `nixpkgs` (7,682 hits across 45,995 files, led by `buildPythonPackage` and `stdenv.mkDerivation`; kept at `info` severity).

## Before (slow)

```nix
stdenv.mkDerivation rec {
  pname = "foo";
  version = "1.0.0";

  src = fetchFromGitHub {
    owner = "example";
    repo = pname;
    rev = "v${version}";
    hash = "sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=";
  };
}
```

## After (fast)

```nix
stdenv.mkDerivation (finalAttrs: {
  pname = "foo";
  version = "1.0.0";

  src = fetchFromGitHub {
    owner = "example";
    repo = finalAttrs.pname;
    rev = "v${finalAttrs.version}";
    hash = "sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=";
  };
})
```

## When to ignore / Edge cases

- **Builders without `finalAttrs` support**: Some older or custom wrapper builders do not yet accept a function argument (`finalAttrs: { ... }`); check the builder's definition or use a `let` binding for shared constants (`version`, `pname`) instead of `rec`.
- **Advisory priority**: Keep refactoring focused on actively edited derivations or hot package sets; suppress legacy packages with `# nixperf: ignore[PERF022]`.

## See also

[RT016](#rt016), [PERF019](#perf019)
