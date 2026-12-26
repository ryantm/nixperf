# Cross-Evaluator Benchmark Suite Results

- **Nix**: `nix (Determinate Nix 3.25.0) 2.35.6` | **iets**: `iets 0.4.1` | **Runs**: median of 3 | **CPU**: 12th Gen Intel(R) Core(TM) i7-1280P (20 logical CPUs)
- **Cases**: 37 total, 37/37 semantic equivalence passed

| Case | Category | Nix Before (ms) | Nix After (ms) | Nix Speedup | iets-1w Before (ms) | iets-1w After (ms) | iets-1w Speedup | iets-4w After (ms) | Nix/iets-1w (Before) | Nix/iets-1w (After) | Nix RSS B->A (MiB) | iets-1w Arena B->A (MiB) | Equiv |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|:---:|
| `fusion_map_map` | `algebraic_fusion` | 119.3 | 117.5 | **1.02x** | 34.7 | 27.0 | **1.29x** | 32.9 | 3.43x | 4.35x | 86.8 -> 80.3 | 34.34 -> 24.80 | PASS |
| `fusion_filter_filter` | `algebraic_fusion` | 144.6 | 152.6 | **0.95x** | 41.1 | 36.9 | **1.11x** | 40.0 | 3.52x | 4.13x | 74.5 -> 72.6 | 16.54 -> 13.68 | PASS |
| `fusion_concat_map` | `algebraic_fusion` | 49.0 | 42.2 | **1.16x** | 11.2 | 9.8 | **1.14x** | 16.2 | 4.36x | 4.30x | 56.5 -> 55.1 | 17.18 -> 13.74 | PASS |
| `fusion_length_map` | `algebraic_fusion` | 41.0 | 36.1 | **1.13x** | 8.8 | 6.3 | **1.39x** | 8.1 | 4.66x | 5.71x | 65.5 -> 55.8 | 18.32 -> 9.16 | PASS |
| `fusion_triple_map_chain` | `algebraic_fusion` | 129.8 | 114.8 | **1.13x** | 39.7 | 33.3 | **1.19x** | 26.8 | 3.27x | 3.45x | 85.3 -> 75.5 | 35.10 -> 19.85 | PASS |
| `fusion_map_filter_vs_concatmap` | `algebraic_fusion` | 114.7 | 115.9 | **0.99x** | 27.6 | 29.5 | **0.94x** | 33.7 | 4.16x | 3.93x | 70.7 -> 68.1 | 17.56 -> 16.79 | PASS |
| `deforest_genlist_map` | `deforestation` | 130.9 | 115.6 | **1.13x** | 33.1 | 27.1 | **1.22x** | 31.5 | 3.95x | 4.27x | 83.8 -> 76.4 | 29.76 -> 18.32 | PASS |
| `deforest_concatstrings_map_genlist` | `deforestation` | 70.2 | 59.1 | **1.19x** | 37.1 | 29.7 | **1.25x** | 33.9 | 1.89x | 1.99x | 61.4 -> 56.6 | 21.32 -> 16.74 | PASS |
| `deforest_listtoattrs_map_genlist` | `deforestation` | 81.9 | 74.2 | **1.10x** | 44.3 | 42.1 | **1.05x** | 47.5 | 1.85x | 1.76x | 64.3 -> 61.1 | 20.36 -> 17.31 | PASS |
| `deforest_fold_concat_vs_concatlists` | `deforestation` | 154.7 | 27.8 | **5.57x** | 384.0 | 4.8 | **80.67x** | 7.1 | 0.40x | 5.84x | 355.6 -> 40.5 | 305.72 -> 0.50 | PASS |
| `deforest_multi_stage_pipeline` | `deforestation` | 175.6 | 159.9 | **1.10x** | 50.6 | 40.8 | **1.24x** | 46.7 | 3.47x | 3.92x | 91.2 -> 82.7 | 34.98 -> 20.99 | PASS |
| `quad_foldl_list_append` | `quadratic_folds` | 143.0 | 32.7 | **4.38x** | 99.3 | 5.1 | **19.32x** | 6.9 | 1.44x | 6.36x | 303.2 -> 41.0 | 245.16 -> 0.80 | PASS |
| `quad_foldl_attrset_update` | `quadratic_folds` | 120.8 | 28.6 | **4.22x** | 18.8 | 7.5 | **2.49x** | 9.7 | 6.43x | 3.80x | 66.3 -> 41.0 | 28.44 -> 1.19 | PASS |
| `quad_foldl_string_concat` | `quadratic_folds` | 169.0 | 33.3 | **5.07x** | 178.8 | 6.4 | **28.11x** | 8.5 | 0.95x | 5.24x | 364.2 -> 40.3 | 298.60 -> 0.81 | PASS |
| `quad_lib_unique_strings` | `quadratic_folds` | 79.1 | 29.3 | **2.70x** | 44.8 | 6.8 | **6.55x** | 9.5 | 1.77x | 4.28x | 56.2 -> 41.0 | 12.40 -> 0.65 | PASS |
| `quad_lib_subtract_lists` | `quadratic_folds` | 100.2 | 29.1 | **3.45x** | 73.1 | 5.9 | **12.31x** | 7.9 | 1.37x | 4.89x | 40.5 -> 41.0 | 0.84 -> 1.00 | PASS |
| `quad_foldr_list_cons` | `quadratic_folds` | 77.1 | 30.4 | **2.54x** | 23.6 | 5.2 | **4.56x** | 6.5 | 3.26x | 5.87x | 133.4 -> 40.2 | 78.15 -> 0.46 | PASS |
| `attrs_attrnames_map_vs_mapattrs` | `attrset_ops` | 129.8 | 95.5 | **1.36x** | 58.3 | 43.7 | **1.33x** | 47.5 | 2.23x | 2.19x | 75.5 -> 70.8 | 27.07 -> 22.19 | PASS |
| `attrs_elem_attrnames_vs_hasattr` | `attrset_ops` | 301.9 | 30.2 | **9.99x** | 106.3 | 6.5 | **16.48x** | 8.3 | 2.84x | 4.69x | 72.1 -> 40.4 | 31.18 -> 0.62 | PASS |
| `attrs_map_select_vs_attrvalues` | `attrset_ops` | 114.4 | 101.1 | **1.13x** | 57.9 | 50.6 | **1.15x** | 49.7 | 1.97x | 2.00x | 73.5 -> 69.6 | 26.21 -> 22.40 | PASS |
| `attrs_removeattrs_fold_vs_batch` | `attrset_ops` | 95.8 | 29.9 | **3.21x** | 23.1 | 7.4 | **3.13x** | 10.7 | 4.15x | 4.05x | 137.4 -> 41.0 | 92.56 -> 0.93 | PASS |
| `attrs_recursiveupdate_vs_shallow` | `attrset_ops` | 62.0 | 52.1 | **1.19x** | 22.4 | 17.7 | **1.26x** | 18.1 | 2.77x | 2.94x | 53.3 -> 48.5 | 8.92 -> 6.06 | PASS |
| `str_foldl_plus_vs_concatstringssep` | `string_ops` | 193.7 | 33.7 | **5.75x** | 237.9 | 7.4 | **32.06x** | 8.1 | 0.81x | 4.54x | 375.1 -> 40.6 | 321.53 -> 0.93 | PASS |
| `str_match_vs_substring_prefix` | `string_ops` | 157.7 | 124.0 | **1.27x** | 53.8 | 51.7 | **1.04x** | 40.6 | 2.93x | 2.40x | 59.5 -> 61.8 | 17.99 -> 17.99 | PASS |
| `str_stringtocharacters_length` | `string_ops` | 29.9 | 26.8 | **1.11x** | 6.8 | 5.2 | **1.31x** | 7.0 | 4.41x | 5.17x | 42.4 -> 40.1 | 1.36 -> 0.28 | PASS |
| `str_replacestrings_fold_vs_batch` | `string_ops` | 58.0 | 35.6 | **1.63x** | 25.6 | 12.9 | **1.97x** | 14.6 | 2.27x | 2.76x | 45.8 -> 39.7 | 4.80 -> 0.19 | PASS |
| `evalmodules_many_small_vs_coalesced` | `evalmodules` | 38.6 | 36.8 | **1.05x** | 9.9 | 9.4 | **1.05x** | 12.6 | 3.91x | 3.89x | 42.5 -> 42.0 | 1.81 -> 1.50 | PASS |
| `evalmodules_mkmerge_attrs_vs_single` | `evalmodules` | 34.2 | 38.6 | **0.88x** | 9.4 | 8.3 | **1.13x** | 11.5 | 3.62x | 4.64x | 41.9 -> 41.6 | 1.19 -> 1.03 | PASS |
| `evalmodules_submodule_hoisted_type` | `evalmodules` | 50.2 | 46.8 | **1.07x** | 15.6 | 14.2 | **1.10x** | 12.5 | 3.23x | 3.30x | 46.4 -> 45.6 | 4.73 -> 4.06 | PASS |
| `closure_rec_vs_let` | `closure_leaks` | 121.4 | 129.4 | **0.94x** | 29.9 | 28.6 | **1.05x** | 30.8 | 4.06x | 4.52x | 88.0 -> 88.3 | 32.05 -> 30.91 | PASS |
| `closure_with_scope_vs_inherit` | `closure_leaks` | 108.6 | 107.5 | **1.01x** | 33.9 | 27.9 | **1.21x** | 26.9 | 3.20x | 3.85x | 66.2 -> 66.3 | 15.36 -> 15.36 | PASS |
| `closure_freevar_hoist_attr_select` | `closure_leaks` | 116.5 | 97.8 | **1.19x** | 35.3 | 23.6 | **1.50x** | 27.4 | 3.30x | 4.14x | 70.8 -> 70.4 | 19.18 -> 19.18 | PASS |
| `whnf_foldl_lazy_vs_strict` | `whnf_thunk_leaks` | 88.7 | 41.5 | **2.13x** | 29.0 | 9.7 | **3.00x** | 8.8 | 3.06x | 4.30x | 53.5 -> 44.4 | 7.09 -> 2.40 | PASS |
| `whnf_pair_acc_unforced_vs_seq` | `whnf_thunk_leaks` | 69.1 | 77.2 | **0.89x** | 19.7 | 18.6 | **1.06x** | 16.8 | 3.50x | 4.14x | 55.6 -> 59.5 | 8.37 -> 12.49 | PASS |
| `whnf_rec_dfs_vs_genericclosure` | `whnf_thunk_leaks` | 54.6 | 28.5 | **1.92x** | 20.8 | 5.1 | **4.08x** | 5.7 | 2.62x | 5.59x | 63.0 -> 39.1 | 15.55 -> 0.17 | PASS |
| `parallel_wide_attrset_eval` | `parallel_scaling` | 100.7 | 105.5 | **0.95x** | 99.4 | 99.5 | **1.00x** | 45.4 | 1.01x | 1.06x | 171.9 -> 171.9 | 39.08 -> 39.08 | PASS |
| `parallel_independent_list_work` | `parallel_scaling` | 65.0 | 61.7 | **1.05x** | 294.7 | 299.1 | **0.99x** | 58.4 | 0.22x | 0.21x | 83.0 -> 83.2 | 26.98 -> 26.97 | PASS |
