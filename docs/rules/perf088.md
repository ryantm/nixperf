# PERF088 — `builtins.sort` comparator invokes pure-Nix parsing/allocation on every comparison {#perf088}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF088` (`expensive-sort-comparator`) |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF088]` |

## Why it hurts

`builtins.sort` runs an O(n log n) comparison sort (`std::stable_sort` in C++ Nix), invoking the comparator lambda on pairs of elements repeatedly. Calling expensive parsing or allocation helpers—`lib.splitString`, `builtins.split`, `builtins.match`, `lib.toLower`, `lib.toUpper`, `builtins.replaceStrings`, `builtins.readFile`, `builtins.fromJSON`, or `builtins.fromTOML`—inside the comparator recomputes the same sort key O(log n) times for every element instead of once.

In C++ Nix, repeated regex/string splitting inside comparators drives 25%–96% extra Boehm GC allocations and 34%–70% more thunks. In `iets`, every redundant intermediate list, regex match, and string allocation remains live in the bump arena for the duration of evaluation.

## Before (slow)

```nix
builtins.sort (
  a: b:
  builtins.elemAt (lib.splitString "-" a) 1
  < builtins.elemAt (lib.splitString "-" b) 1
) entries
```

## After (fast)

```nix
let
  decorated = builtins.map (v: {
    inherit v;
    k = builtins.elemAt (lib.splitString "-" v) 1;
  }) entries;
  sorted = builtins.sort (a: b: a.k < b.k) decorated;
in
builtins.map (x: x.v) sorted
```

## When to ignore / Edge cases

- **Tiny lists**: For lists with fewer than ~15 elements, the Schwarzian (decorate–sort–undecorate) transform's extra wrapper attrsets can match or slightly exceed the comparator savings.
- **Custom comparison semantics**: If comparing two keys requires a relational function rather than `<` (such as `builtins.compareVersions`), still pre-extract the version string once per element, then sort with `a: b: builtins.compareVersions a.k b.k < 0`.
- Suppress on tiny or cold one-shot sorts with `# nixperf: ignore[PERF088]`.

## See also

[PERF052](#perf052), [PERF101](#perf101), [PERF121](#perf121), [RT011](#rt011), [RT022](#rt022)
