# Runtime Anomalies {#anomalies}

`nixperf profile` and `nixperf optimize` automatically analyze OS `getrusage` metrics, Nix evaluator counters (`NIX_SHOW_STATS`, `NIX_COUNT_CALLS`), flamegraph samples, and IFD events to surface **31 runtime performance anomalies** (`RT001`–`RT031`).

| Code | Anomaly | Related Static Rules |
| --- | --- | --- |
| [RT001](#rt001) | Quadratic attribute set update (`//`) copying | [PERF002](#perf002), [PERF004](#perf004) |
| [RT002](#rt002) | Heavy list concatenation (`++`) allocation churn | [PERF001](#perf001), [PERF008](#perf008), [PERF025](#perf025) |
| [RT003](#rt003) | High Boehm GC overhead during evaluation | [RT001](#rt001), [RT002](#rt002), [RT004](#rt004), [RT009](#rt009) |
| [RT004](#rt004) | High evaluator memory footprint | [PERF014](#perf014), [PERF015](#perf015), [RT003](#rt003), [RT005](#rt005) |
| [RT005](#rt005) | Repeated Nixpkgs / extensible fixpoint or `import` evaluations | [PERF014](#perf014), [PERF015](#perf015), [PERF021](#perf021) |
| [RT006](#rt006) | High filesystem / parsing primop volume during evaluation | [PERF016](#perf016), [PERF020](#perf020), [PERF021](#perf021) |
| [RT007](#rt007) | Import From Derivation (IFD) executed during evaluation | [PERF017](#perf017) |
| [RT008](#rt008) | High dynamic attribute lookup volume (`nrLookups`) | [PERF018](#perf018) |
| [RT009](#rt009) | Very high thunk allocation count | [PERF013](#perf013), [PERF023](#perf023), [PERF025](#perf025), [PERF026](#perf026) |
| [RT010](#rt010) | Dominant evaluation hotspot | [LLM Workflow](#llm-workflow) |
| [RT011](#rt011) | High regex / string-scanning primop volume | [PERF024](#perf024), [PERF119](#perf119), [PERF121](#perf121), [PERF122](#perf122) |
| [RT012](#rt012) | Excessive `builtins.tryEval` calls during evaluation | [PERF109](#perf109) |
| [RT013](#rt013) | Heavy `builtins.deepSeq` graph forcing | [PERF107](#perf107) |
| [RT014](#rt014) | High linear `elem` or attrset-rebuild primop churn | [PERF005](#perf005), [PERF086](#perf086), [PERF113](#perf113) |
| [RT015](#rt015) | High non-GC'd SymbolTable memory growth | [RT004](#rt004), [PERF111](#perf111) |
| [RT016](#rt016) | High closure `Env` allocation or pure-Nix function dispatch overhead | [PERF094](#perf094), [PERF101](#perf101), [PERF103](#perf103), [PERF115](#perf115) |
| [RT017](#rt017) | Evaluation I/O stall, high kernel Sys CPU, or eval-time fetching | [PERF016](#perf016), [PERF077](#perf077), [PERF100](#perf100), [PERF110](#perf110), [PERF122](#perf122) |
| [RT018](#rt018) | Concentrated single-site attribute lookup hotspot | [RT008](#rt008), [PERF018](#perf018), [PERF112](#perf112) |
| [RT019](#rt019) | Deep pure-Nix recursion stack detected in flamegraph | [RT009](#rt009), [PERF013](#perf013), [PERF025](#perf025), [PERF130](#perf130) |
| [RT020](#rt020) | Parallel-eval fiber thunk contention detected | [RT005](#rt005), [RT010](#rt010), [RT017](#rt017) |
| [RT021](#rt021) | High `derivationStrict` instantiation volume during evaluation | [PERF070](#perf070), [PERF087](#perf087), [PERF089](#perf089) |
| [RT022](#rt022) | Heavy `sort`, `compareVersions`, or `genericClosure` primop volume | [PERF088](#perf088), [PERF101](#perf101) |
| [RT023](#rt023) | High string-serialization / joining primop volume (`toJSON`/`concatStringsSep`/`toString`) | [PERF076](#perf076), [PERF099](#perf099), [PERF209](#perf209) |
| [RT024](#rt024) | High store-copying or cryptographic hashing volume during evaluation | [PERF016](#perf016), [PERF122](#perf122), [PERF123](#perf123) |
| [RT025](#rt025) | Uncached `scopedImport` or impure `getFlake`/`exec` primop executed at eval time | [PERF108](#perf108), [PERF210](#perf210) |
| [RT026](#rt026) | Heavy NixOS module-system option merging / `mkIf` push-down amplification | [PERF070](#perf070), [PERF084](#perf084), [PERF116](#perf116) |
| [RT027](#rt027) | High indexed or head/tail list-traversal primop volume (`elemAt`/`head`/`tail`) | [PERF013](#perf013), [PERF040](#perf040), [PERF062](#perf062) |
| [RT028](#rt028) | High `removeAttrs`/`functionArgs`/`intersectAttrs` introspection & pruning volume | [PERF137](#perf137), [PERF166](#perf166) |
| [RT029](#rt029) | Excessive `iets` `store-add` NAR volume | [PERF016](#perf016), [PERF122](#perf122) |
| [RT030](#rt030) | High `iets` IR compilation overhead | [RT005](#rt005), [RT010](#rt010) |
| [RT031](#rt031) | `iets` bump-arena memory bloat | [PERF001](#perf001), [PERF002](#perf002), [PERF004](#perf004), [PERF008](#perf008) |
