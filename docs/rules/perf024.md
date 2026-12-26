# PERF024: Nested `builtins.replaceStrings` calls allocate intermediate strings {#perf024}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF024` |
| **Slug** | `chained-replace-strings` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | No (manual refactor) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF024]` |

## Why it hurts

Each `builtins.replaceStrings from to s` call scans the entire input string `s`, checks every pattern in `from` at each byte offset, and allocates a brand-new output string (plus merged string context). Nesting `k` calls allocates `k - 1` throwaway intermediate copies of the full text:

- **C++ Nix**: Performs `k` full linear scans over `s` and allocates `k` full-sized string buffers on the Boehm GC heap ([RT011](#rt011)).
- **`iets`**: Every intermediate replaced string stays permanently in the bump-allocated worker arena, multiplying string RSS by `k` on large generated configs or scripts.

## Before (slow)

```nix
# Scans and allocates the full string twice
builtins.replaceStrings [ "\n" ] [ " " ] (
  builtins.replaceStrings [ "\t" ] [ " " ] text
)
```

## After (fast)

```nix
# Single-pass scan and single output string allocation
builtins.replaceStrings [ "\n" "\t" ] [ " " " " ] text
```

## When to ignore / Edge cases

- **Dependent / sequential replacements (CRITICAL)**: `builtins.replaceStrings` performs *simultaneous* left-to-right replacement without re-scanning already-emitted output. Do **not** merge nested calls when the outer replacement intentionally matches text produced by the inner replacement (e.g., collapsing `"--"` after replacing `" "` with `"-"`), or when one `from` pattern is a prefix of another and order matters.
- **Small strings**: On tiny strings (e.g., short version tags), the allocation difference is negligible; suppress intentional multi-stage normalization pipelines with `# nixperf: ignore[PERF024]`.

## See also

[RT011](#rt011), [PERF003](#perf003)
