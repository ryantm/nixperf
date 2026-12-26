# PERF235: Escaping closure in `let` pins an unreferenced heavy sibling binding in its lexical `Env` frame {#perf235}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF235` |
| **Slug** | `closure-env-space-leak` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF235]` |

## Overview

Grounded in **Safe-for-Space Closure Representation** research (Shao & Appel, LFP 1994), `PERF235` computes the transitive free-variable closure of lambdas escaping from a `let` block. In C++ Nix (`libexpr`), closures capture a pointer to their entire enclosing lexical `Env` frame. If a `let` block binds a heavy parsed or imported value (`fromJSON`, `fromTOML`, `importJSON`, `importTOML`, `readFile`, `readDir`, `import nixpkgs`, `listFilesRecursive`) alongside an escaping lambda that does **not** reference it, the closure pins that heavy value in Boehm GC memory for its entire lifetime.

## Why this is slow

Because C++ Nix's `Env` frame holds all sibling bindings of a `let` block together, Boehm GC cannot reclaim a large parsed JSON/TOML tree or `nixpkgs` set as long as any returned closure pointing to that `Env` remains reachable (measured **-69.1% eval CPU** on Nix 2.35 when narrowing the heavy binding out of the escaping closure's `let`).

> [!NOTE]
> **Evaluator note (`iets`):** Evaluators using bump-allocated arenas without mid-evaluation garbage collection (such as `iets 0.4.1`) are unaffected by closure `Env` retention (`+0.8%` time, `0.0%` arena bytes, `-0.1%` RSS). This rule primarily targets C++ Nix / Lix's Boehm GC.

## Bad

```nix
let
  hugeLock = builtins.fromJSON (builtins.readFile ./package-lock.json);
  helper = x: x + 1;
in
helper
```

## Good

```nix
let
  helper = x: x + 1;
in
helper
```

## How to fix

Move heavy bindings into a narrower inner `let` or define escaping functions outside the `let` block containing heavy unreferenced siblings.

## Related

[PERF021](#perf021), [PERF229](#perf229), [RT004](#rt004), [RT016](#rt016)
