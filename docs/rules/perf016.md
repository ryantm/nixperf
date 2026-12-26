# PERF016: Unfiltered `./.` root path copied directly into Nix store {#perf016}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF016` |
| **Slug** | `unfiltered-root-path` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | No (manual refactor) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF016]` |

## Why it hurts

Passing `./.` (or `../.`) directly to `src = ./.;`, `builtins.path { path = ./.; }` without a `filter`, or `"${./.}"` copies and NAR-hashes the entire directory tree into `/nix/store` during evaluation:

- **C++ Nix**: Walks every file under the root (including `.git`, `target`, `result`, `node_modules`), paying heavy filesystem stat/read I/O and SHA-256 NAR hashing during evaluation ([RT006](#rt006), [RT017](#rt017), [RT024](#rt024)). Any edit to an unrelated file like `README.md` changes the source hash and invalidates downstream derivation caches.
- **`iets`**: Generates massive `store-add` NAR serialization volume during evaluation ([RT029](#rt029)), stalling worker threads behind synchronous store ingestion.

Observed across 14 sites in `nixpkgs`.

## Before (slow)

```nix
stdenv.mkDerivation {
  pname = "app";
  version = "1.0";
  src = ./.;
}
```

## After (fast)

```nix
stdenv.mkDerivation {
  pname = "app";
  version = "1.0";
  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.unions [
      ./src
      ./Cargo.toml
      ./Cargo.lock
    ];
  };
}
```

For simpler exclusion filtering, use `lib.cleanSource ./.` or `lib.cleanSourceWith { src = ./.; filter = ...; }`.

## When to ignore / Edge cases

- **Already filtered via `cleanSourceWith` / `fileset`**: Passing `src = ./.;` as the input attribute *inside* `lib.cleanSourceWith { src = ./.; filter = ...; }` or `root = ./.;` inside `lib.fileset.toSource` does **not** copy the unfiltered root — only the filtered subset enters `/nix/store`.
- **Inside a Git flake**: Flakes already copy only git-tracked files to the store once per flake eval, but `src = ./.` still includes every tracked file (docs, CI configs, unrelated packages) and busts build caches on unrelated commits. Suppress genuinely whole-repo packages with `# nixperf: ignore[PERF016]`.

## See also

[RT006](#rt006), [RT017](#rt017), [RT024](#rt024), [RT029](#rt029), [PERF020](#perf020), [PERF236](#perf236)
