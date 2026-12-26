# PERF199 — Identity `concatMap (x: x)` / `concatMap lib.id` instead of `builtins.concatLists` {#perf199}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF199` |
| **Slug** | `identity-concat-map` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF199]` |

## Why it hurts

`builtins.concatMap f xs` invokes the Nix closure `f` on every element of `xs`, allocating an `Env` frame and thunk per element before concatenating the resulting sublists. When `f` is the identity function `(x: x)` or `lib.id`, all $n$ closure dispatches return each element unchanged — work that native C++ `builtins.concatLists xs` skips entirely.

- **C++ Nix**: `builtins.concatLists xs` computes the total output length in a tight C++ loop, allocates one flat `Value*` array, and copies pointers directly without invoking a single Nix closure, cutting **50%–67% of GC allocations** and **100% of `Env` frames and Nix function calls**.
- **`iets`**: Eliminates $n$ dead closure-application `Env` frames from worker bump arenas and lets `concatLists` run in a single native primop pass.

## Before (slow)

```nix
{
  flat1 = builtins.concatMap (x: x) listOfLists;
  flat2 = builtins.concatMap lib.id listOfLists;
}
```

## After (fast)

```nix
{
  flat1 = builtins.concatLists listOfLists;
  flat2 = builtins.concatLists listOfLists;
}
```

## When to ignore / Edge cases

- **Exact semantic equivalence**: For any list of lists `xs`, `builtins.concatMap (x: x) xs` and `builtins.concatLists xs` produce identical values, preserve element laziness identically, and raise the same type error if an element is not a list.
- **Empty list**: `builtins.concatMap f [ ]` simplifies directly to `[ ]` ([PERF200](#perf200)).
- **Non-identity mappings**: Only identity callbacks (`x: x`, `lib.id`, `id`) trigger `PERF199`. Suppress with `# nixperf: ignore[PERF199]` only in synthetic tests.

## See also

[PERF008](#perf008), [PERF023](#perf023), [PERF076](#perf076), [PERF188](#perf188), [RT002](#rt002), [RT016](#rt016)
