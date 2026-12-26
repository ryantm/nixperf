# Research & Empirical Benchmarks {#research}

`nixperf` combines programming-language analysis techniques (E-Graph equality saturation, Cooper-Harvey-Kennedy dominator trees, deterministic asymptotic complexity fitting, and whole-program dependency graphs) with empirical measurements across both **Determinate Nix 2.35.6** (C++ Boehm-GC evaluator) and **Rust `iets 0.4.1`** (bump-arena parallel evaluator).

All numbers below are directly measured on a 14-core Intel i7-1280P Linux 7.3 host with eval caches disabled (`--no-eval-cache` / `--no-cache`, median of 3 runs) and recorded in [`benchmarks/RESULTS.md`](https://github.com/ryantm/nixperf/blob/main/benchmarks/RESULTS.md).

---

## 1. Nix E-Graph Equality Saturation & Calibrated Dual Cost Models

Traditional AST linters suffer from the **phase-ordering problem**: rewriting `concatLists (map (x: if p x then [ f x ] else []) xs)` or multi-stage `lib.pipe` chains requires composing several intermediate algebraic identities whose profitability depends on the target evaluator's allocation model.

`nixperf superopt` lowers Nix sub-expressions into a pure-Go E-Graph and saturates them against semantics-preserving algebraic laws (map/filter fusion, deforestation, `catAttrs`/`intersectAttrs`/`removeAttrs` synthesis, `lib.pipe` unfolding, and linear `let`-inlining), then extracts the minimum-cost term under one of three empirically calibrated cost models:

- **`-target nix`**: Calibrated to C++ Nix 2.35 (Boehm GC + C++ primop fast paths).
- **`-target iets`**: Calibrated to `iets 0.4.1`, assigning higher weight to intermediate list/string/attrset allocations because `iets`'s bump arena never frees short-lived garbage.
- **`-target both`**: Joint cost model favoring rewrites that win on both evaluators.

### Measured Target Sensitivity on `nixpkgs/lib` (281 files)

Running `nixperf superopt` across all 281 files of `nixpkgs/lib` completes in **71–82 ms**:

| Target | `-min-drop` | Sites Explored | Optimizations | Total Calibrated Cost Drop | Wall Time |
| --- | ---: | ---: | ---: | ---: | ---: |
| `nix` | 50 | 500 | 11 | 3,006.0 | 82.4 ms |
| `iets` | 50 | 509 | 9 | **4,102.2 (+36.5%)** | 71.3 ms |
| `both` | 50 | 500 | 11 | 3,598.6 | 78.7 ms |
| `nix` | 5 | 484 | 17 | 3,239.0 | 77.0 ms |
| `iets` | 5 | 484 | 17 | **4,339.2 (+34.0%)** | 74.0 ms |
| `both` | 5 | 484 | 17 | 3,783.6 | 75.0 ms |

Because bump-arena churn dominates `iets` performance, `-target iets` scores **+36.5% higher calibrated savings** on deforestation sites (for example, `lib/tests/maintainers.nix:32` drops `-77.3%` on `iets` vs `-71.7%` on `nix`, and `lib/lists.nix:389` drops `-51.1%` on `iets` vs `-41.2%` on `nix`), while pruning low-impact `let`-inlining sites that do not meaningfully reduce arena pressure.

---

## 2. Deterministic Empirical Asymptotic Complexity Profiling

Wall-clock timing is noisy for fast sub-50 ms Nix evaluations, making $O(N)$ vs $O(N^2)$ classification unreliable in CI. `nixperf complexity` instead sweeps exact, deterministic evaluator counters (`NIX_SHOW_STATS`, `NIX_COUNT_CALLS`, or `IETS_STATS=1`) across sizes $N \in \{20, 40, 80, 160\}$ and fits power-law exponents ($\alpha$) with goodness-of-fit ($R^2$) and tail-slope verification.

### Autonomous Hunt Results on Upstream `nixpkgs/lib`

Sweeping `lib/lists.nix`, `lib/strings.nix`, and `lib/attrsets.nix` with `nixperf complexity -hunt` automatically tested **145 of 226** exported functions with **100% classification agreement** between Nix 2.35.6 and `iets 0.4.1`, while `iets` completed the hunt **4.92× faster** (**3.22 s** vs **15.86 s**):

| Function | Location | Big-O | Nix Fit ($N=20,40,80,160$) | `iets` Fit ($N=20,40,80,160$) | Forecast @ $N=1,000$ |
| --- | --- | --- | --- | --- | --- |
| `lib.lists.toposort` | `lib/lists.nix:1263` | **$O(N^2)$** | `fn:<anon>`: $\alpha=2.02$, $R^2=1.0000$ | `calls`: $\alpha=1.94$, $R^2=0.9999$ | 510K Nix calls / 1.42M `iets` calls |
| `lib.lists.unique` | `lib/lists.nix:1981` | **$O(N^2)$** | `list.elements`: $\alpha=1.90$, $R^2=0.9998$ | `list_concat.bytes`: $\alpha=1.95$, $R^2=0.9999$ | 458K list elems / 3.81 MB `list_concat` |
| `lib.lists.allUnique` | `lib/lists.nix:2048` | **$O(N^2)$** | `list.elements`: $\alpha=1.90$, $R^2=0.9998$ | `list_concat.bytes`: $\alpha=1.95$, $R^2=0.9999$ | 458K list elems / 3.81 MB `list_concat` |
| `lib.strings.levenshtein` | `lib/strings.nix:3024` | **$O(N^2)$** | `fn:d`: $\alpha=2.00$, $R^2=1.0000$ | `calls`: $\alpha=1.98$, $R^2=1.0000$ | 3.00M `d` calls / 7.88M `iets` calls |

---

## 3. Call-Graph Dominators & Nix vs `iets` Architectural Tradeoffs

### Call-Graph Dominator Choke-Points

Flat flamegraphs often hide structural bottlenecks behind many thin library frames. `nixperf profile` constructs the dynamic call graph from folded stacks (normalizing `«__builtin»` frames across Nix and `iets`) and computes the **Cooper-Harvey-Kennedy iterative dominator tree**, ranking choke-points by `Retained %` subtree weight alongside **Memoization ROI Candidates** and **user-code boundary callers**.

### Boehm GC (Nix 2.35.6) vs Bump Arena (`iets 0.4.1`) Across 37 Benchmarks

Across our 37-case cross-evaluator suite (**37/37 semantic equivalence PASS**, 666 total evaluations):

- **`iets 0.4.1 --workers 1` beats Determinate Nix 2.35.6 on 33/37 baseline workloads (median 3.20× faster) and 36/37 optimized workloads (median 4.14× faster).**
- **Bump-Arena Amplification**: Because `iets` never collects discarded intermediate allocations, quadratic allocation patterns punish `iets` far harder than Boehm-GC Nix — and eliminating them yields massive speedups on `iets`:

| Rewrite | Nix 2.35.6 (Before → After) | Nix Gain | `iets-1w` (Before → After) | `iets-1w` Gain | `iets` Arena (Before → After) |
| --- | ---: | ---: | ---: | ---: | ---: |
| `foldl' (a: b: a ++ b) [] -> concatLists` | 154.7 → 27.8 ms | **5.57×** | 384.0 → 4.8 ms | **80.67×** | 305.7 → 0.5 MiB |
| `foldl' (a: b: a + b) "" -> concatStringsSep ""` | 193.7 → 33.7 ms | **5.75×** | 237.9 → 7.4 ms | **32.06×** | 321.5 → 0.9 MiB |
| `foldl' (acc: s: acc + "," + s) -> concatStringsSep ","` | 169.0 → 33.3 ms | **5.07×** | 178.8 → 6.4 ms | **28.11×** | 298.6 → 0.8 MiB |
| `foldl' (acc: x: acc ++ [f x]) [] -> map f` | 143.0 → 32.7 ms | **4.38×** | 99.3 → 5.1 ms | **19.32×** | 245.2 → 0.8 MiB |
| `elem k (attrNames s) -> hasAttr k s` | 301.9 → 30.2 ms | **9.99×** | 106.3 → 6.5 ms | **16.48×** | 31.2 → 0.6 MiB |

- **Multi-Worker `iets` Scaling (`--workers 4`)**: On genuinely parallel strict workloads, `--workers 4` achieves **2.19×** speedup on `parallel_wide_attrset_eval` (`99.5 → 45.4 ms`, beating Nix's `105.5 ms` by **2.32×** with **2.83× lower RSS**: `60.8` vs `171.9 MiB`) and **5.12×** speedup on `parallel_independent_list_work` (`299.1 → 58.4 ms`).
- **Real-World `nixpkgs/lib` Duels (`nixperf duel`)**: Across 6 `nixpkgs/lib` workloads (`evalModules` with 200 typed modules, `recursiveUpdate` with 2,400 leaves, `versionOlder` sort of 2,500 versions, `concatMapStringsSep` over 30k items, `lib.unique` on 2,500 items, and `attrNames`), `iets` won **6/6** with **2.12×–5.62×** speedup and **25%–32% lower peak RSS** (6/6 output-equivalent).
- **Honest Non-Wins**: `map f (filter p xs) -> concatMap (if p then [f] else [])` at 50% selectivity regressed slightly on both evaluators (**0.99×** Nix, **0.94×** `iets-1w`) because per-match singleton list allocation outweighs a second pass at high selectivity — a key empirical signal encoded directly into `nixperf`'s cost model.

---

## 4. Whole-Repo Throughput & Dependency/Blame Graph Analysis

- **Whole-`nixpkgs` Linter Throughput**: Scanning all **45,995 `.nix` files** (`114.32 MiB`) in `nixpkgs` completes in **1,052.4 ms** internal analysis time (**43,704 files/s**, **108.62 MiB/s**) with **0 parse errors** and **0 same-span overlapping auto-fixes**, emitting 21,164 diagnostics across 242 rules (`1,257.5 ms` end-to-end including JSON serialization).
- **Whole-Repo Dependency & Blame Graph (`nixperf graph`)**: On a real 56-file NixOS configuration repo (`nixfiles`, 4,777 AST nodes, 62 edges), `nixperf graph` finishes in **7.66 ms** and automatically surfaces diamond parameterized imports, 7 heavy blame chains (`import nixpkgs`, repeated `readFile`, overlay extensions, JSON/TOML parses), and duplicate `nixpkgs` lock fixpoints (`f684076` vs `e713fda`).
