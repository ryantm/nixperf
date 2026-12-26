# PERF080 — `"${./.}/subpath"` or `"${./dir}/file"` copies the entire parent directory into `/nix/store` {#perf080}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF080` (`parent-dir-path-interpolation`) |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | Yes (`nixperf lint -fix` safely rewrites inside `readFile`/`readDir`/`pathExists`/`import`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF080]` |

## Why it hurts

Interpolating a Nix path inside a string (`"${./.}"` or `"${./dir}"`) triggers `coerceToString` with `copyToStore = true`: Nix recursively NAR-hashes and copies the **entire interpolated directory tree** into `/nix/store` before appending `"/subpath"`.

- **C++ Nix:**
  - Inside `builtins.readFile "${./.}/config.toml"`, Nix hashes and copies the whole repository into `/nix/store` on every unrelated file edit, instead of reading `./config.toml` directly from disk with zero store I/O ([RT024](#rt024)).
  - In a derivation attribute (`configFile = "${./.}/config.toml";`), the resulting string carries a string context pointing to the *entire* parent directory store path, invalidating the derivation's build cache whenever any unrelated sibling file changes.
- **`iets`:** Triggers expensive `store-add` NAR ingestion (`RT029`) of the entire parent tree during evaluation, stalling worker threads on disk hashing and store writes.

## Before (slow)

```nix
{
  cfgText = builtins.readFile "${./.}/config.toml";
  cfgPath = "${./configs}/app.conf";
}
```

## After (fast)

```nix
{
  cfgText = builtins.readFile ./config.toml;
  cfgPath = "${./configs/app.conf}";
}
```

## When to ignore / Edge cases

- **Auto-fix safety boundary:** Inside `builtins.readFile`, `builtins.readDir`, `builtins.pathExists`, and `import`, rewriting `"${./.}/config.toml"` → `./config.toml` is 100% semantically identical and applied safely by `nixperf lint -fix`.
- **Standalone string `basename` caveat:** For standalone strings, narrowing `"${./configs}/app.conf"` to `"${./configs/app.conf}"` changes the store path from `/nix/store/<dir-hash>-configs/app.conf` to `/nix/store/<file-hash>-app.conf` — which changes `basename` (prefixing the hash) if a downstream tool parses the filename literally. Use `lib.fileset.toSource` or `builtins.path` if you must preserve the exact filename without copying sibling files.
- **Intentional sibling access:** If the program consuming the path resolves relative sibling files from `dirname(cfgPath)`, the parent directory truly must be in the store; filter it with `lib.fileset.toSource` and suppress with `# nixperf: ignore[PERF080]`.

## See also

[PERF016](#perf016), [PERF020](#perf020), [PERF044](#perf044), [PERF110](#perf110), [RT024](#rt024), [RT029](#rt029)
