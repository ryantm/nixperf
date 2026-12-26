# PERF044 — `lib.filesystem.listFilesRecursive` called on repository or parent root (`./.` or `../.`) {#perf044}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF044` (`root-list-files-recursive`) |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF044]` |

## Why it hurts

`lib.filesystem.listFilesRecursive` recursively invokes `builtins.readDir` on every subdirectory it discovers. Pointing it at `./.` or `../.` walks the entire repository tree during evaluation — including build outputs, `result` symlinks, `.git`, `node_modules`, `target/`, or editor swap files outside flakes.

- **C++ Nix:** Issues recursive `readdir`/`stat` syscalls during evaluation, interns every discovered filename into the permanent non-GC'd `SymbolTable`, allocates nested `readDir` attrsets and concatenated path lists, and busts the flake evaluation cache whenever any unrelated file in the repo changes.
- **`iets`:** Performs the same blocking filesystem traversal and accumulates all intermediate `readDir` attrsets and path strings in bump arenas; when used to feed `imports` or `builtins.path`, it also delays parallel thunk scheduling behind root directory I/O.

## Before (slow)

```nix
let
  allFiles = lib.filesystem.listFilesRecursive ./.;
in
builtins.filter (p: lib.hasSuffix ".nix" (toString p)) allFiles
```

## After (fast)

```nix
# Scope traversal to a dedicated subdirectory:
let
  moduleFiles = lib.filesystem.listFilesRecursive ./modules;
in
builtins.filter (p: lib.hasSuffix ".nix" (toString p)) moduleFiles
```

## When to ignore / Edge cases

- **Flake git-tracking caveat:** Inside a Git-tracked flake, `./.` is already copied to `/nix/store` without untracked files, reducing `.git`/`target` hazard — however, walking the entire flake root still stats every tracked file and invalidates evaluation when unrelated docs or assets change. Scoping to `./modules` or `./pkgs` (or using `lib.fileset` for build sources) remains strictly faster.
- **Subdirectory `default.nix`:** If `./.` is inside a tiny isolated leaf subdirectory rather than the repository root, the cost is bounded; suppress with `# nixperf: ignore[PERF044]`.

## See also

[PERF016](#perf016), [PERF020](#perf020), [PERF083](#perf083), [RT006](#rt006)
