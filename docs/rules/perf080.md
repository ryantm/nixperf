# PERF080: `"${./.}/subpath"` or `"${./dir}/file"` copies the entire parent directory into `/nix/store` {#perf080}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF080` |
| **Slug** | `parent-dir-path-interpolation` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-Fixable** | Yes (Safe inside `readFile`/`readDir`/`pathExists`/`import`) |
| **Suppress** | `# nixperf: ignore[PERF080]` |

## Overview

Interpolating a parent directory path before a static subpath (`"${./.}/config.toml"` or `"${./subdir}/file"`) forces Nix to copy and hash the **entire parent directory** into `/nix/store` just to reference a single file.

## Why this is slow

- When passed to `builtins.readFile "${./.}/config.toml"`, Nix hashes and copies the whole repository tree into `/nix/store` on every unrelated change instead of reading `./config.toml` directly from disk.
- As a standalone string, `"${./.}/config.toml"` creates a store path covering the entire repo, invalidating downstream build caches whenever any sibling file changes.

## Bad

```nix
builtins.readFile "${./.}/config.toml"
```

## Good

```nix
builtins.readFile ./config.toml
```

## How to fix

- Inside `builtins.readFile`, `builtins.readDir`, `builtins.pathExists`, or `import`: `nixperf lint -fix` safely rewrites `"${./.}/config.toml"` to `./config.toml` (100% semantically identical and avoids store copying completely).
- For standalone strings: narrow to `"${./config.toml}"` or `lib.fileset.toSource` (marked non-safe because `"${./config.toml}"` produces `/nix/store/<hash>-config.toml`, which changes `basename` if a consumer inspects the filename).

## Related

[PERF016](#perf016), [PERF020](#perf020), [PERF044](#perf044)
