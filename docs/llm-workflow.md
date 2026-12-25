# LLM Nix Optimization Workflow {#llm-workflow}

`nixperf` is built to give LLMs a **closed-loop, evidence-driven** workflow for optimizing Nix evaluation time, CPU, and memory usage without drowning the context window in raw multi-megabyte flamegraphs.

## The 4-Step Optimization Loop

### Step 1: Capture a Baseline Dossier (Static + Dynamic)

```sh
nixperf optimize -save-baseline /tmp/nixperf-before.json <target>
```

The Markdown output fits in ~1–3K tokens and gives the LLM:

1. **Priority 1: Confirmed-Hot Pathological Patterns** — static lint rules ([`PERF001`–`PERF214`](#rules)) directly matched to lines active in the runtime flamegraph, plus **Priority 1b: Profile-Guided Dynamic Hotspots (`PG001`–`PG012`)** for scale-dependent patterns (`lib.unique`, dynamic `elem`, `mkMerge`/`evalModules`, `deepSeq`/`callPackage`, `recursiveUpdate`, regex/string parsing, legacy source filters, JSON/TOML I/O, O(n^2) `lib` helpers, hot `//`/`++`/`==`/`with` operators, fileset/store-path traversals, and pure-Nix config generators) confirmed hot at ≥2% runtime share.
2. **Headline Metrics** — wall time, user/sys CPU, GC time & fraction, peak RSS, GC total allocated bytes (churn vs live retention), thunks, function/primop calls, `//` value copies, and `++` list concats.
3. **Runtime Anomalies ([`RT001`–`RT025`](#anomalies))** — automatic diagnoses of quadratic `//`, heavy `++`, GC thrashing, repeated `pkgs.extend`/`import nixpkgs`, IFD, excessive I/O primops, deep recursion, parallel fiber contention, heavy derivation/sort/serialization/store-copy churn, uncached `scopedImport`/`getFlake`, and dominant hotspots.
4. **User-Code Boundary Attribution** — time spent deep inside `<nixpkgs>/lib/...` attributed back to the deepest caller in your repo, with inline source lines.
5. **Recursion-Collapsed Hot Call Paths** — compact stacks with `[xN]` cycle collapsing.

### Step 2: Apply Deterministic Auto-Fixes First

```sh
nixperf lint -fix-dry-run -diff <paths>
nixperf lint -fix <paths>
```

Safe deterministic rewrites handle 165 rules including [PERF001](#perf001), [PERF002](#perf002) (when `lib` is in scope), [PERF003](#perf003), [PERF006](#perf006), [PERF008](#perf008), [PERF009](#perf009), [PERF010](#perf010), [PERF011](#perf011), [PERF012](#perf012), [PERF013](#perf013), [PERF019](#perf019), [PERF023](#perf023), [PERF028](#perf028)–[PERF043](#perf043), [PERF045](#perf045)–[PERF057](#perf057), [PERF059](#perf059)–[PERF064](#perf064), [PERF066](#perf066)–[PERF069](#perf069), [PERF072](#perf072)–[PERF076](#perf076), [PERF080](#perf080), [PERF082](#perf082), [PERF084](#perf084)–[PERF086](#perf086), [PERF094](#perf094)–[PERF099](#perf099), [PERF101](#perf101)–[PERF103](#perf103), [PERF106](#perf106), [PERF113](#perf113)–[PERF120](#perf120), [PERF125](#perf125)–[PERF131](#perf131), [PERF133](#perf133)–[PERF168](#perf168), [PERF170](#perf170)–[PERF201](#perf201), [PERF203](#perf203)–[PERF209](#perf209), and [PERF211](#perf211)–[PERF214](#perf214).

### Step 3: Refactor Remaining Hotspots Using Trace Evidence

Use the diagnostic evidence in the trace to pick the right refactor:

- **High `nrOpUpdateValuesCopied / nrOpUpdates` ([RT001](#rt001))**: Replace left-folded `//` with `lib.mergeAttrsList` ($O(n \log n)$, preserves right-bias) or `builtins.listToAttrs` ($O(n)$, first-wins).
- **High `list.concats` / `list.bytes` ([RT002](#rt002))**: Replace `foldl' (acc: x: acc ++ ...)` with `builtins.map`, `builtins.concatMap`, or `builtins.concatLists`.
- **High `Peak RSS` with low churn ([RT004](#rt004) + [RT005](#rt005))**: Look for multiple `import nixpkgs {}` or repeated `pkgs.extend` / `evalModules` calls; hoist `pkgs` and compose overlays once with `lib.composeManyExtensions`.
- **High `GC Total Allocated` >> `Peak RSS` ([RT003](#rt003) / [RT004](#rt004))**: Allocation churn in folds, pure-Nix recursion (`lib.flatten`, `lib.foldr`, recursive `tail`), or repeated `attrNames` allocations.
- **High `readDir`/`readFile`/`fromJSON` ([RT006](#rt006))**: Hoist constant I/O outside lambdas/maps and narrow `readDir` directories.
- **IFD ([RT007](#rt007))**: Eliminate `readFile`/`import` on derivation outputs.

### Step 4: Verify Semantic Equivalence and Measure Deltas

Always verify that the evaluated output (e.g., `outPath`/`drvPath` or `--json` value) is unchanged, then compare performance:

```sh
nixperf profile -runs 3 -json-out /tmp/nixperf-after.json <target> >/dev/null
nixperf compare /tmp/nixperf-before.json /tmp/nixperf-after.json
```

Only keep changes that preserve exact semantics and yield verified improvements in wall time, CPU, peak RSS, or GC allocations.
