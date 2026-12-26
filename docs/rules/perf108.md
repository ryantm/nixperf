# PERF108 — `builtins.scopedImport` bypasses `fileEvalCache` and leaks parsed AST nodes {#perf108}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF108` (`scoped-import-uncached`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF108]` |

## Why it hurts

Regular `builtins.import ./file.nix` memoizes both path resolution (`importResolutionCache`) and the parsed/evaluated file (`fileEvalCache`), so importing the same `.nix` file 1,000 times parses it only once. `builtins.scopedImport scope ./file.nix` injects arbitrary bindings into the file's lexical scope, so C++ Nix **cannot** reuse `fileEvalCache`—every call re-reads the file from disk, re-runs the lexer/parser, and allocates a fresh AST tree into C++ Nix's non-garbage-collected `mem.exprs` arena, leaking memory permanently for the lifetime of the process.

In `iets`, repeated `scopedImport` similarly bypasses parsed-file sharing, forcing repeated parsing, IR compilation (`RT030`), and permanent bump-arena growth.

## Before (slow)

```nix
builtins.map (cfg: builtins.scopedImport cfg ./template.nix) configs
```

## After (fast)

```nix
# template.nix takes its scope explicitly as a function parameter: `{ name, port, ... }: ...`
let
  renderTemplate = import ./template.nix;
in
builtins.map renderTemplate configs
```

## When to ignore / Edge cases

- **Evaluating unmodified third-party Nix expressions**: If you must evaluate an external `.nix` file that expects custom builtins or ambient globals (e.g. a Nix sandbox/REPL or legacy expression you cannot change into a function), `scopedImport` may be unavoidable. Call it as rarely as possible and avoid calling it inside loops.
- **Even a single top-level call**: A one-shot top-level `scopedImport` leaks only one copy of that file's AST, though converting the target to a function `import ./file.nix scope` is cleaner, more explicit, and avoids non-standard scoping.
- Suppress unavoidable uses with `# nixperf: ignore[PERF108]`.

## See also

[PERF014](#perf014), [PERF021](#perf021), [PERF079](#perf079), [RT005](#rt005), [RT025](#rt025), [RT030](#rt030)
