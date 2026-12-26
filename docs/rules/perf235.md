# PERF235 — Escaping closure in `let` pins an unreferenced heavy sibling binding in its lexical `Env` frame (C++ Nix Boehm GC) {#perf235}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF235` (`closure-env-space-leak`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | No (advisory) |
| **Evaluator impact** | `C++ Nix specific` |

## Why it hurts

Grounded in Safe-for-Space Closure Representation (Shao & Appel, LFP 1994), `PERF235` computes the transitive free-variable set of lambdas escaping from a `let` block. In C++ Nix (`libexpr`), closures do **not** copy only their free variables—they store a pointer to the **entire enclosing lexical `Env` frame**. If a `let` block binds both a heavy parsed/imported value (`fromJSON`, `fromTOML`, `importJSON`, `importTOML`, `readFile`, `readDir`, `import nixpkgs`, `listFilesRecursive`) and an escaping lambda that does **not** reference it, Boehm GC cannot reclaim that heavy value for as long as the closure stays reachable.

- **C++ Nix (`C++ Nix specific`)**: Pinning large parsed JSON/TOML trees or `nixpkgs` sets in `Env` frames inflates live RSS and causes Boehm GC to repeatedly mark dead objects (measured **-69.1% eval CPU** on C++ Nix 2.35 when narrowing the heavy binding out of the escaping closure's `let`).
- **`iets`**: Bump-arena evaluators without mid-evaluation garbage collection (`iets 0.4.1`) are unaffected (`+0.8%` time, `0.0%` arena bytes, `-0.1%` RSS), since nothing is reclaimed mid-eval anyway.

## Before (slow)

```nix
let
  # Pinned in the shared `let` Env frame even though `helper` never uses it
  hugeLock = builtins.fromJSON (builtins.readFile ./package-lock.json);
  summary = hugeLock.name;
  helper = x: x + 1;
in
{ inherit summary helper; }
```

## After (fast)

```nix
let
  summary =
    let
      hugeLock = builtins.fromJSON (builtins.readFile ./package-lock.json);
    in
    hugeLock.name;
  helper = x: x + 1;
in
{ inherit summary helper; }
```

## When to ignore / Edge cases

- **Only when `hugeLock` is actually forced**: If the heavy sibling is a lazy thunk that is never forced during evaluation, it only holds an unevaluated thunk rather than a large parsed tree.
- **`iets`-only workflows**: If you exclusively evaluate with `iets` (or another bump-arena evaluator), this rule yields no benefit; suppress with `# nixperf: ignore[PERF235]`.
- **Short-lived evaluations**: If the heavy sibling stays live for the entire evaluation anyway (for instance, exported directly in the top-level result), narrowing the `let` scope will not free it earlier.

## See also

[PERF021](#perf021), [PERF228](#perf228), [PERF229](#perf229), [RT003](#rt003), [RT004](#rt004), [RT016](#rt016)
