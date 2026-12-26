# PERF142: `if builtins.hasAttr k s then builtins.getAttr k s else default` performs two lookups instead of `s.${k} or default` {#perf142}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF142` |
| **Slug** | `if-has-attr-get-attr-over-or` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF142]` |

## Why it hurts

Attribute sets in Nix are sorted arrays searched in O(log N) time. Writing `if builtins.hasAttr k s then builtins.getAttr k s else default` forces the evaluator to resolve two primop calls (`hasAttr` and `getAttr`), intern or evaluate `k` twice, and perform **two** O(log N) binary searches on `s` whenever the key exists.

Nix's native `s.${k} or default` (or `s.k or default` for static keys) is a single AST/bytecode `ExprSelect` operation that checks presence and extracts the value in **one** O(log N) lookup with zero primop call overhead — cutting **50% of attribute lookups** in both **C++ Nix** and **`iets`**, while avoiding extra primop application thunks in bump-allocated arenas.

## Before (slow)

```nix
value = if builtins.hasAttr key table then builtins.getAttr key table else null;
port = if builtins.hasAttr "port" cfg then builtins.getAttr "port" cfg else 8080;
```

## After (fast)

```nix
value = table.${key} or null;
port = cfg.port or 8080;
```

## When to ignore / Edge cases

- **Strict type check on non-attrset `s`**: `builtins.hasAttr k s` throws a type error if `s` is not an attribute set (e.g., `null` or a list), whereas `s.${k} or default` silently returns `default` when `s` is not an attrset. Keep the explicit check only if you rely on throwing when `s` is not an attrset.
- **Precedence of `or` defaults**: In Nix grammar, the right-hand side of `or` parses at `expr_select` precedence, so compound defaults must be parenthesized (`table.${key} or (a + b)`). `nixperf lint -fix` inserts parentheses automatically whenever needed.
- **Nested lookups**: For multi-level paths, `s.a.b or default` checks every segment in one native expression without nested `if hasAttr` pyramids.
- Suppress specific cases with `# nixperf: ignore[PERF142]`.

## See also

[PERF045](#perf045), [PERF117](#perf117)
