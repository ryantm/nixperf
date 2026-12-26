# PERF105 — Chained binary string `+` allocates quadratic copies and re-parses string context at each `+` {#perf105}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF105` (`chained-string-plus`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | No |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF105]` |

## Why it hurts

Unlike string interpolation `"${a}/${b}/${c}"`—which Nix's parser flattens into a **single** multi-part `ExprConcatStrings` node that builds the result in one pass—chained binary `+` operators (`a + "/" + b + "/" + c + "/" + d`) parse into a left-nested tree of binary `ExprConcatStrings` nodes. Evaluating a chain of `k` `+` operators allocates `k` intermediate strings, copies the growing prefix O(k^2) bytes, and merges `NixStringContext` sets at every single `+` step.

In C++ Nix, this causes 22%–90% extra Boehm GC allocations (worst when concatenating strings carrying store-path contexts like derivation paths). In `iets`, the impact is amplified because every intermediate string buffer stays permanently allocated inside the worker's bump arena until evaluation ends.

## Before (slow)

```nix
"prefix-" + a + "-" + b + "-" + c + "-suffix"
```

## After (fast)

```nix
"prefix-${a}-${b}-${c}-suffix"
```

## When to ignore / Edge cases

- **NEVER convert path concatenation (`./dir + "/sub"`) to `"${./dir}/sub"`**: Adding a string to a Nix path literal (`./dir + "/file"`) produces a pure path value without touching `/nix/store`, whereas interpolating `"${./dir}/file"` copies the entire `./dir` tree into `/nix/store` (see [PERF080](#perf080)). `PERF105` automatically skips chains containing path literals.
- **Readability on multi-line build scripts**: For multi-line shell scripts or config files, indented strings `''...''` with `${...}` interpolation are both faster and cleaner than chaining `+ "\n" +`.
- **Short 1–2 `+` expressions**: Chains with fewer than 3 `+` operators are not flagged. Suppress with `# nixperf: ignore[PERF105]`.

## See also

[PERF003](#perf003), [PERF080](#perf080), [PERF099](#perf099), [RT023](#rt023), [RT031](#rt031)
