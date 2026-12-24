# PERF105: Chained binary string `+` allocates quadratic copies and re-parses string context at each `+` {#perf105}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF105` |
| **Slug** | `chained-string-plus` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF105]` |

## Overview

In C++ Nix's parser (`src/libexpr/parser/parser.y`), binary string concatenation `a + b + c + d` is **not** flattened — it creates `k - 1` nested two-element `ExprConcatStrings` nodes. In contrast, a single interpolated string `"${a}${b}${c}${d}"` is parsed as one flat `ExprConcatStrings` node.

## Why this is slow

Evaluating `s1 + s2 + ... + sK` copies the growing prefix into `K - 1` intermediate `StringData` buffers (quadratic prefix copying) and re-parses and re-serializes `NixStringContext` into a `std::set` at every `+` operator. Combining into a single interpolated string reduces GC allocations by **22%–90%** across `n = 50..2000` (and more when strings carry store-path context).

## Bad

```nix
"a/" + s + "/b/" + t + "/c"
```

## Good

```nix
"a/${s}/b/${t}/c"
```

## How to fix

Combine chained string `+` expressions into a single interpolated string `"..."` or indented string `''...''`. Note: do **not** convert path concatenations like `./dir + "/sub"` to `"${./dir}/sub"`, as path interpolation copies `./dir` into `/nix/store` (see [PERF080](#perf080)).

## Related

[PERF003](#perf003), [PERF080](#perf080), [PERF099](#perf099)
