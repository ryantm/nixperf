# Runtime Anomalies {#anomalies}

`nixperf profile` and `nixperf optimize` automatically analyze OS `getrusage` metrics, Nix evaluator counters (`NIX_SHOW_STATS`, `NIX_COUNT_CALLS`), flamegraph samples, and IFD events to surface **10 runtime performance anomalies** (`RT001`–`RT010`).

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
