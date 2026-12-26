# Static Lint Rules {#rules}

`nixperf lint` checks Nix files in a single parallel AST pass (>108 MiB/s on 45,995 `nixpkgs` files, 0 parse errors) plus cross-file import/data-read and `flake.lock` analysis against **242 pathological Nix performance rules** (`PERF001`–`PERF242`), 183 of which support semantics-preserving multi-pass converged deterministic auto-fixes via `nixperf lint -fix`.

Each rule carries an **Evaluator** impact classification grounded in cross-evaluator benchmarks (Determinate Nix 2.35 Boehm GC vs `iets 0.4.1` bump-arena):

- `both` (166) — Impacts both C++ Nix and Rust `iets` evaluators.
- `iets-amplified` (74) — Hurts both evaluators, with amplified penalty on `iets` because its non-GC bump arena never reclaims intermediate allocations.
- `nix-boehm-gc` (1) — Specific to C++ Nix Boehm-GC / exception-unwinding internals.
- `legacy-nix-only` (1) — Specific to legacy C++ Nix evaluator behavior.

| Rule | Slug | Severity | Category | Evaluator | Auto-Fix | Summary |
| --- | --- | --- | --- | --- | --- | --- |
| [PERF001](#perf001) | `quadratic-list-concat` | error | complexity | `iets-amplified` | yes | Quadratic list concatenation inside fold |
| [PERF002](#perf002) | `quadratic-attrset-update` | error | complexity | `iets-amplified` | yes | Quadratic attribute set merge (`//`) inside fold |
| [PERF003](#perf003) | `quadratic-string-concat` | error | complexity | `iets-amplified` | yes | Quadratic string concatenation inside fold |
| [PERF004](#perf004) | `quadratic-recursive-update` | error | complexity | `iets-amplified` | no | Quadratic `lib.recursiveUpdate` inside fold |
| [PERF005](#perf005) | `elem-in-loop` | warning | complexity | `both` | no | Linear `elem` scan inside list/attrset traversal |
| [PERF006](#perf006) | `length-filter-check` | warning | evaluation | `iets-amplified` | yes | Testing emptiness via `filter` instead of short-circuiting `builtins.any` |
| [PERF007](#perf007) | `head-of-filter` | warning | evaluation | `iets-amplified` | no | `head (filter pred xs)` evaluates entire list instead of short-circuiting |
| [PERF008](#perf008) | `concat-lists-of-map` | warning | evaluation | `iets-amplified` | yes | `concatLists (map f xs)` can be fused into `builtins.concatMap` |
| [PERF009](#perf009) | `attr-names-elem-lookup` | warning | complexity | `iets-amplified` | yes | `elem k (attrNames s)` allocates all keys and scans linearly |
| [PERF010](#perf010) | `map-attrs-via-list-to-attrs` | warning | evaluation | `iets-amplified` | yes | Rebuilding an attrset via `listToAttrs (map ... (attrNames s))` instead of `builtins.mapAttrs` |
| [PERF011](#perf011) | `empty-attrset-via-attrnames` | warning | evaluation | `iets-amplified` | yes | Checking empty attrset via `attrNames` allocates all keys |
| [PERF012](#perf012) | `gen-list-elem-at` | warning | evaluation | `both` | yes | `genList (i: ... elemAt xs i ...) (length xs)` instead of `builtins.map` |
| [PERF013](#perf013) | `lazy-foldr-accumulator` | warning | memory | `both` | yes | Lazy `foldr` used for strict numeric reduction |
| [PERF014](#perf014) | `repeated-import-nixpkgs` | error | nixpkgs | `both` | no | Repeated or per-call `import nixpkgs` instantiation |
| [PERF015](#perf015) | `repeated-pkgs-extend` | error | nixpkgs | `both` | no | Chained or repeated `pkgs.extend` / `pkgs.appendOverlays` re-evaluates Nixpkgs |
| [PERF016](#perf016) | `unfiltered-root-path` | warning | io | `both` | no | Unfiltered `./.` root path copied directly into Nix store |
| [PERF017](#perf017) | `import-from-derivation` | warning | io | `both` | no | Potential Import From Derivation (IFD) |
| [PERF018](#perf018) | `expensive-with-scope` | warning | scope | `both` | no | Nested or wide `with` scope degrades lookup performance and GC |
| [PERF019](#perf019) | `unnecessary-rec` | info | memory | `both` | yes | Unnecessary `rec` attribute set with no self-references |
| [PERF020](#perf020) | `root-read-dir` | warning | io | `both` | no | `builtins.readDir` called on repository or parent root (`./.` or `../.`) |
| [PERF021](#perf021) | `loop-invariant-io-in-lambda` | warning | io | `both` | no | Constant-path I/O or import inside lambda body |
| [PERF022](#perf022) | `mkderivation-rec` | info | nixpkgs | `both` | no | `mkDerivation rec { ... }` instead of `finalAttrs:` fixed-point |
| [PERF023](#perf023) | `lib-flatten-over-concat` | warning | evaluation | `iets-amplified` | yes | Pure-Nix `lib.flatten` used where native `builtins.concatMap` or `builtins.concatLists` suffices |
| [PERF024](#perf024) | `chained-replace-strings` | info | evaluation | `both` | no | Nested `builtins.replaceStrings` calls allocate intermediate strings |
| [PERF025](#perf025) | `recursive-tail` | warning | complexity | `iets-amplified` | no | Recursive `tail` copies the remaining list array on every step |
| [PERF026](#perf026) | `lazy-foldl` | warning | memory | `both` | no | Pure-Nix lazy `foldl` allocates an O(n) thunk chain |
| [PERF027](#perf027) | `length-empty-list-check` | info | evaluation | `both` | no | Checking list emptiness via `length xs == 0` instead of `xs == []` |
| [PERF028](#perf028) | `foldl-boolean-or-and` | warning | evaluation | `both` | yes | `foldl'` with `\|\|`/`&&` evaluates all elements instead of short-circuiting |
| [PERF029](#perf029) | `redundant-map-attr-names-get-attr` | warning | evaluation | `iets-amplified` | yes | `map (k: s.${k}) (attrNames s)` allocates keys and looks up every attribute instead of `builtins.attrValues` |
| [PERF030](#perf030) | `map-attrs-to-list-unused-key` | warning | memory | `iets-amplified` | yes | `mapAttrsToList` / `attrValues (mapAttrs ...)` discards the key and allocates a throwaway attrset |
| [PERF031](#perf031) | `filter-attrs-remove-attrs` | warning | evaluation | `iets-amplified` | yes | `filterAttrs` excluding keys by name instead of native `builtins.removeAttrs` |
| [PERF032](#perf032) | `filter-attrs-intersect-attrs` | warning | evaluation | `iets-amplified` | yes | `filterAttrs` selecting keys present in another set/list instead of `builtins.intersectAttrs` |
| [PERF033](#perf033) | `attr-values-or-names-of-filter-attrs` | warning | memory | `iets-amplified` | yes | `attrValues`/`attrNames` over `filterAttrs` allocates a throwaway intermediate attrset |
| [PERF034](#perf034) | `map-attrs-prime-same-key` | warning | evaluation | `iets-amplified` | yes | `lib.mapAttrs'` keeping the same attribute name instead of native `builtins.mapAttrs` |
| [PERF035](#perf035) | `gen-attrs-of-attr-names` | warning | evaluation | `iets-amplified` | yes | `lib.genAttrs (attrNames s) ...` rebuilds attrset via `listToAttrs` instead of `builtins.mapAttrs` |
| [PERF036](#perf036) | `any-eq-or-all-neq-over-elem` | warning | evaluation | `both` | yes | `any (x: x == target)` invokes Nix lambdas instead of native `builtins.elem` |
| [PERF037](#perf037) | `elem-any-all-of-map` | warning | evaluation | `iets-amplified` | yes | `any`/`all` over `map` allocates an intermediate list instead of fusing into `builtins.any`/`builtins.all` |
| [PERF038](#perf038) | `chained-list-concat` | warning | complexity | `iets-amplified` | yes | Long chained list concatenation (`++`) copies intermediate arrays repeatedly |
| [PERF039](#perf039) | `subtract-or-intersect-lists-attr-names` | warning | complexity | `both` | yes | `subtractLists`/`intersectLists` with `attrNames s` scans linearly in O(n * m) instead of O(n log m) `hasAttr` |
| [PERF040](#perf040) | `map-of-range` | info | memory | `iets-amplified` | yes | `map f (lib.range 0 (n - 1))` allocates an intermediate integer list instead of `builtins.genList` |
| [PERF041](#perf041) | `head-of-reverse-list` | warning | memory | `iets-amplified` | yes | `head (reverseList xs)` allocates a full reversed copy just to get the last element |
| [PERF042](#perf042) | `concat-strings-intersperse` | warning | memory | `iets-amplified` | yes | `concatStrings (intersperse sep xs)` allocates an interleaved list instead of `builtins.concatStringsSep` |
| [PERF043](#perf043) | `filter-of-filter` | info | memory | `iets-amplified` | yes | Nested `filter p (filter q xs)` allocates an intermediate filtered list |
| [PERF044](#perf044) | `root-list-files-recursive` | warning | io | `both` | no | `lib.filesystem.listFilesRecursive` called on repository or parent root (`./.` or `../.`) |
| [PERF045](#perf045) | `static-attr-path-helper` | warning | evaluation | `both` | yes | `attrByPath`/`hasAttrByPath`/`getAttrFromPath`/`setAttrByPath` with a static literal path |
| [PERF046](#perf046) | `foldl-attrs-unused-key` | warning | evaluation | `both` | yes | `lib.foldlAttrs` ignores the attribute key instead of folding `builtins.attrValues` |
| [PERF047](#perf047) | `concat-map-attrs-string-sep-unused-key` | warning | memory | `iets-amplified` | yes | `lib.concatMapAttrsStringSep` ignores the attribute key and allocates a throwaway attrset |
| [PERF048](#perf048) | `concat-map-singleton-or-filter` | warning | evaluation | `iets-amplified` | yes | `concatMap` returning singleton/optional lists instead of `builtins.map` or `builtins.filter` |
| [PERF049](#perf049) | `identity-concat-map-strings` | warning | evaluation | `both` | yes | `concatMapStringsSep`/`concatMapStrings` with identity function instead of `builtins.concatStringsSep` |
| [PERF050](#perf050) | `intersect-or-subtract-lists-empty-check` | warning | evaluation | `both` | yes | Testing `intersectLists`/`subtractLists` emptiness instead of short-circuiting `builtins.any`/`builtins.all` |
| [PERF051](#perf051) | `count-zero-check` | warning | evaluation | `both` | yes | Checking `lib.count pred xs == 0` / `> 0` instead of short-circuiting `builtins.any` |
| [PERF052](#perf052) | `reverse-list-of-sort` | warning | memory | `iets-amplified` | yes | `lib.reverseList (builtins.sort ...)` allocates an extra reversed copy instead of inverting the comparator |
| [PERF053](#perf053) | `fold-remove-attrs` | error | complexity | `iets-amplified` | yes | Folding `builtins.removeAttrs` one key at a time instead of a single bulk call |
| [PERF054](#perf054) | `redundant-unique` | warning | complexity | `iets-amplified` | yes | Redundant O(n^2) `lib.unique` on an already-unique list (`attrNames` or nested `unique`) |
| [PERF055](#perf055) | `cubic-unique-in-fold` | error | complexity | `iets-amplified` | yes | O(n^2) `lib.unique` called inside a fold accumulator causes O(n^3) blowup |
| [PERF056](#perf056) | `map-attrs-to-list-filter-attrs-unused-key` | warning | memory | `iets-amplified` | yes | `mapAttrsToList` over `filterAttrs` ignores keys and allocates two throwaway attrsets |
| [PERF057](#perf057) | `list-to-attrs-name-value-pair` | info | evaluation | `both` | yes | `lib.nameValuePair` inside `listToAttrs (map ...)` or `lib.mapAttrs'` adds per-element closure overhead |
| [PERF058](#perf058) | `map-attr-of-filter-has-attr` | info | evaluation | `iets-amplified` | no | `map (x: x.k) (filter (x: x ? k) xs)` runs two passes instead of native `builtins.catAttrs` |
| [PERF059](#perf059) | `head-of-tail-or-drop` | warning | memory | `iets-amplified` | yes | `head (tail xs)` / `head (drop n xs)` / `last (reverseList xs)` copies the list just to index one element |
| [PERF060](#perf060) | `filter-of-unique` | warning | complexity | `iets-amplified` | yes | `filter pred (lib.unique xs)` runs O(n^2) deduplication before shrinking the list |
| [PERF061](#perf061) | `merge-attrs-list-small-literal` | warning | evaluation | `both` | yes | `lib.mergeAttrsList` on a 1–3 element literal list adds pure-Nix divide-and-conquer overhead over `//` |
| [PERF062](#perf062) | `imap-unused-index` | warning | evaluation | `both` | yes | `lib.imap0` / `lib.imap1` ignores the index parameter instead of using `builtins.map` |
| [PERF063](#perf063) | `any-elem-over-attr-names` | warning | complexity | `both` | yes | `any (k: elem k list) (attrNames s)` allocates keys and scans in O(n * m) instead of O(m log n) `hasAttr` |
| [PERF064](#perf064) | `lib-remove-over-filter` | info | evaluation | `both` | yes | `lib.remove val xs` wraps `builtins.filter` in pure Nix |
| [PERF065](#perf065) | `repeated-static-read-file` | warning | io | `both` | no | Same static path read multiple times via `readFile`/`readDir`/`importJSON`/`importTOML` in one file |
| [PERF066](#perf066) | `lib-override-existing` | info | evaluation | `both` | yes | `lib.overrideExisting a b` runs pure-Nix `mapAttrs` lookup instead of `a // builtins.intersectAttrs a b` |
| [PERF067](#perf067) | `filter-attrs-of-filter-attrs` | warning | memory | `iets-amplified` | yes | Nested `filterAttrs p (filterAttrs q s)` allocates two intermediate attrsets in pure Nix |
| [PERF068](#perf068) | `optional-helper-in-loop` | info | evaluation | `both` | yes | `lib.optional`/`optionals`/`optionalAttrs`/`optionalString` inside traversal loop adds curried closure churn |
| [PERF069](#perf069) | `redundant-or-fusable-pipe` | warning | evaluation | `iets-amplified` | yes | Redundant 0–1 stage `lib.pipe` or fusable adjacent stages inside `lib.pipe` |
| [PERF070](#perf070) | `strict-attrs-of-in-module-option` | info | nixpkgs | `both` | no | `lib.types.attrsOf` on package sets or nested attrsets strictly evaluates every attribute |
| [PERF071](#perf071) | `length-unique-duplicate-check` | warning | complexity | `iets-amplified` | no | Checking list uniqueness via `length (lib.unique xs) == length xs` runs in O(n^2) |
| [PERF072](#perf072) | `flake-import-nixpkgs-system-only` | warning | nixpkgs | `both` | yes | `import nixpkgs { inherit system; }` in a flake re-instantiates Nixpkgs instead of `legacyPackages.${system}` |
| [PERF073](#perf073) | `find-first-null-check` | warning | evaluation | `both` | yes | `lib.findFirst pred null xs != null` scans via pure-Nix `foldl'` instead of short-circuiting `builtins.any`/`builtins.elem` |
| [PERF074](#perf074) | `elem-singleton-or-empty-list` | info | evaluation | `both` | yes | `builtins.elem x [ a ]` or `builtins.elem x [ ]` invokes list membership primop for a 0–1 element literal |
| [PERF075](#perf075) | `filter-nonnull-of-map-if` | warning | memory | `iets-amplified` | yes | `filter (x: x != null) (map (x: if cond then expr else null) xs)` allocates null sentinels before filtering |
| [PERF076](#perf076) | `identity-collection-transform` | warning | memory | `both` | yes | No-op or redundant transform (`map (x: x)`, `attrNames (mapAttrs ...)`, `hasAttr k (mapAttrs ...)`, `length (stringToCharacters s)`, `toString "str"`, `replaceStrings [] [] s`, `concatLists [ xs ]`) |
| [PERF077](#perf077) | `unpinned-fetch-tarball` | warning | io | `both` | no | `builtins.fetchTarball` without a `sha256`/`hash` re-downloads on TTL expiry during evaluation |
| [PERF078](#perf078) | `duplicate-nixpkgs-flake-input` | warning | nixpkgs | `both` | no | Flake input locks a duplicate `nixpkgs` instance in `flake.lock` |
| [PERF079](#perf079) | `repeated-cross-file-import-call` | warning | nixpkgs | `both` | no | Repeated cross-file `import nixpkgs` or parameterized `import ./file.nix { ... }` calls |
| [PERF080](#perf080) | `parent-dir-path-interpolation` | warning | io | `both` | yes | `"${./.}/subpath"` or `"${./dir}/file"` copies the entire parent directory into `/nix/store` |
| [PERF081](#perf081) | `impure-eval-cache-buster` | warning | io | `both` | no | Impure builtin (`currentTime`, `currentSystem`, `getEnv`) defeats Nix evaluation caching |
| [PERF082](#perf082) | `module-types-either-or-oneof` | warning | nixpkgs | `both` | yes | `types.either` / `types.oneOf` checks a complex composite type before a cheap scalar type |
| [PERF083](#perf083) | `module-dynamic-imports` | warning | io | `both` | no | Dynamic `imports` using `readDir` / `listFilesRecursive` forces eager traversal of all module files |
| [PERF084](#perf084) | `module-mkmerge-redundant` | warning | nixpkgs | `both` | yes | Redundant `lib.mkMerge` on a singleton or disjoint static attrsets |
| [PERF085](#perf085) | `recursive-update-shallow-rhs` | warning | evaluation | `both` | yes | `lib.recursiveUpdate` with a shallow non-attrset RHS runs pure-Nix recursion instead of `//` |
| [PERF086](#perf086) | `elem-large-static-list-in-loop` | warning | complexity | `both` | yes | `builtins.elem` linearly scans a large static string list (>=12 items) inside a loop |
| [PERF087](#perf087) | `unbounded-recursive-attrset-walk` | warning | complexity | `both` | no | `mapAttrsRecursive`/`filterAttrsRecursive`/`collect` on `pkgs`/`nixpkgs` descends into derivations |
| [PERF088](#perf088) | `expensive-sort-comparator` | warning | complexity | `both` | no | `builtins.sort` comparator invokes pure-Nix parsing/allocation on every comparison |
| [PERF089](#perf089) | `heavy-builder-for-static-file` | info | build | `both` | no | `runCommand` spawns a full `stdenv` builder sandbox for a trivial static file or symlink |
| [PERF090](#perf090) | `mkderivation-missing-skip-phases` | info | build | `both` | no | `mkDerivation` with `dontUnpack`/`src = null` and `installPhase` still runs configure/build phases |
| [PERF091](#perf091) | `single-core-build-phase` | warning | build | `both` | no | Custom `buildPhase` invokes `make` without `-j$NIX_BUILD_CORES` |
| [PERF092](#perf092) | `docker-monolithic-build-image` | info | build | `both` | no | `dockerTools.buildImage` packs everything into one monolithic layer instead of `buildLayeredImage` |
| [PERF093](#perf093) | `fetch-unnecessary-dotgit-or-submodules` | info | build | `both` | no | Git fetcher enables `leaveDotGit = true` or `fetchSubmodules = true` |
| [PERF094](#perf094) | `eta-reducible-loop-callback` | warning | evaluation | `both` | yes | Eta-reducible lambda `(x: f args... x)` inside `map`/`filter`/`any`/`all`/`concatMap` re-applies invariant arguments per element |
| [PERF095](#perf095) | `single-attr-inherit-from-in-loop` | info | memory | `both` | yes | Single-attribute `inherit (expr) a;` inside a loop allocates an extra `Env` frame and thunk |
| [PERF096](#perf096) | `chained-literal-attrset-update` | warning | memory | `iets-amplified` | yes | Chained `//` updates of adjacent plain attrset literals allocate intermediate attrsets |
| [PERF097](#perf097) | `unused-value-attrset-traversal` | warning | memory | `both` | yes | `mapAttrsToList`/`foldlAttrs`/`concatMapAttrsStringSep` ignores the attribute value instead of iterating `builtins.attrNames` |
| [PERF098](#perf098) | `lib-foreach-over-map` | info | evaluation | `both` | yes | `lib.forEach xs f` wraps `builtins.map` in a pure-Nix curried closure |
| [PERF099](#perf099) | `concat-strings-sep-empty-literal-list` | info | memory | `both` | yes | `concatStringsSep`/`concatStrings` on a small literal list allocates a list instead of string interpolation |
| [PERF100](#perf100) | `non-shallow-fetchgit` | warning | io | `both` | no | `builtins.fetchGit` with a remote URL and no `shallow = true;` clones full Git history during evaluation |
| [PERF101](#perf101) | `sort-lambda-less-than` | warning | evaluation | `both` | yes | `builtins.sort (a: b: a < b)` bypasses C++ Nix's `prim_lessThan` fast path |
| [PERF102](#perf102) | `list-concat-in-elem-any-all-length` | warning | memory | `iets-amplified` | yes | `elem`/`any`/`all`/`length` over `a ++ b` allocates and copies the concatenated list |
| [PERF103](#perf103) | `lib-count-over-length-filter` | info | evaluation | `both` | yes | `lib.count pred xs` runs pure-Nix `foldl'` instead of `builtins.length (builtins.filter pred xs)` |
| [PERF104](#perf104) | `inline-attrset-dispatch-in-lambda` | warning | memory | `both` | no | Inline attrset dispatch `{ a = ...; b = ...; }.${x}` inside a lambda/loop allocates a fresh attrset per call |
| [PERF105](#perf105) | `chained-string-plus` | info | memory | `iets-amplified` | no | Chained binary string `+` allocates quadratic copies and re-parses string context at each `+` |
| [PERF106](#perf106) | `empty-let-in` | info | memory | `both` | yes | Empty `let in expr` allocates an unused zero-slot `Env` frame |
| [PERF107](#perf107) | `deep-seq-in-fold` | warning | complexity | `iets-amplified` | no | `builtins.deepSeq` inside a fold re-traverses the entire accumulator in O(n^2 log n) |
| [PERF108](#perf108) | `scoped-import-uncached` | warning | memory | `both` | no | `builtins.scopedImport` bypasses `fileEvalCache` and leaks parsed AST nodes |
| [PERF109](#perf109) | `try-eval-in-loop` | warning | evaluation | `both` | no | `builtins.tryEval` inside a traversal loop unwinds C++ exceptions and registers Boehm GC finalizers |
| [PERF110](#perf110) | `path-literal-in-string-primop` | warning | io | `both` | no | `stringLength`/`substring`/`unsafeDiscardStringContext` on a path literal silently copies it to `/nix/store` |
| [PERF111](#perf111) | `multi-dynamic-attrset-literal` | info | complexity | `legacy-nix-only` | no | Attrset literal mixing many dynamic keys triggers O(K * (S + K) log(S + K)) re-sorting on legacy C++ Nix/Lix |
| [PERF112](#perf112) | `unhoisted-lib-selects-in-loop` | info | evaluation | `both` | no | Repeated `lib.*` attribute lookups inside a loop callback |
| [PERF113](#perf113) | `map-attrs-prime-of-filter-attrs-unused-key` | warning | memory | `iets-amplified` | yes | `mapAttrs'` over `filterAttrs` ignores keys and allocates two throwaway attrsets |
| [PERF114](#perf114) | `redundant-nonempty-optional-guard` | warning | evaluation | `both` | yes | Redundant non-empty guard in `lib.optionals`/`optionalString`/`optionalAttrs` |
| [PERF115](#perf115) | `foldl-lambda-arith-over-builtin` | warning | evaluation | `both` | yes | `builtins.foldl'` with `(a: b: a + b)` / `(a: b: a * b)` misses C++ primop fast path |
| [PERF116](#perf116) | `nested-mk-if` | info | nixpkgs | `both` | yes | Nested `lib.mkIf c1 (lib.mkIf c2 body)` allocates extra module merge wrappers |
| [PERF117](#perf117) | `get-attrs-static-list` | warning | evaluation | `both` | yes | `lib.getAttrs` with a static literal list runs pure-Nix `genAttrs`/`listToAttrs` instead of `inherit` |
| [PERF118](#perf118) | `lib-fold-attrs-lazy-foldr` | warning | complexity | `both` | yes | `lib.foldAttrs` uses lazy pure-Nix `lib.foldr` per key instead of `builtins.zipAttrsWith` |
| [PERF119](#perf119) | `lib-replace-string-over-builtins` | info | evaluation | `both` | yes | `lib.replaceString` wraps `builtins.replaceStrings` in a pure-Nix curried closure |
| [PERF120](#perf120) | `lib-singleton-over-list-literal` | info | evaluation | `both` | yes | `lib.singleton x` invokes a pure-Nix function call instead of `[ x ]` |
| [PERF121](#perf121) | `head-or-last-of-split-string` | warning | memory | `both` | no | `head`/`last`/`elemAt N` over `lib.splitString` runs double-pass regex splitting to extract one segment |
| [PERF122](#perf122) | `legacy-regex-source-filter` | warning | io | `both` | no | Legacy `sourceByRegex`/`sourceByGlobs`/`sourceFilesBySuffices` or stacked `filterSource` |
| [PERF123](#perf123) | `wrap-program-repeated-prefix` | warning | build | `both` | no | `wrapProgram`/`makeWrapper` repeats `--prefix`/`--suffix` on the same env var |
| [PERF124](#perf124) | `string-as-chars-char-subst` | warning | memory | `both` | no | `lib.stringAsChars` allocates N single-character substrings and thunks |
| [PERF125](#perf125) | `concat-map-attrs-over-map-or-filter` | warning | memory | `iets-amplified` | yes | `lib.concatMapAttrs` returning single `{ ${k} = ...; }` instead of `builtins.mapAttrs` / `lib.filterAttrs` |
| [PERF126](#perf126) | `lib-bool-to-string-over-if` | info | evaluation | `both` | yes | `lib.boolToString` wraps a trivial `if` expression in a pure-Nix function call |
| [PERF127](#perf127) | `lib-default-to-over-if` | info | evaluation | `both` | yes | `lib.defaultTo` wraps a null check in a curried pure-Nix closure |
| [PERF128](#perf128) | `length-split-string-infix-check` | warning | memory | `both` | yes | `length (lib.splitString sep s) > 1` runs double-pass regex splitting instead of `lib.hasInfix` |
| [PERF129](#perf129) | `list-to-attrs-of-map-attrs-to-list` | warning | memory | `iets-amplified` | yes | `builtins.listToAttrs (lib.mapAttrsToList ...)` rebuilds an attrset through an intermediate list |
| [PERF130](#perf130) | `compare-lists-with-compare` | warning | complexity | `iets-amplified` | yes | `lib.compareLists lib.compare` runs O(n^2) pure-Nix `tail` recursion instead of native list comparison |
| [PERF131](#perf131) | `lib-is-derivation-in-loop` | info | evaluation | `both` | yes | `lib.isDerivation` inside a traversal loop adds per-element function call overhead |
| [PERF132](#perf132) | `lib-drop-one-over-tail` | info | memory | `both` | no | `lib.drop 1 xs` runs pure-Nix `genList` + `elemAt` instead of C++ `builtins.tail` |
| [PERF133](#perf133) | `map-attrs-of-gen-attrs` | warning | memory | `iets-amplified` | yes | `mapAttrs` / `mapAttrs'` over `lib.genAttrs` allocates and sorts an intermediate attrset twice |
| [PERF134](#perf134) | `all-neq-over-not-elem` | warning | evaluation | `both` | yes | `all (x: x != val) xs` dispatches a Nix closure per element instead of negated C++ `builtins.elem` |
| [PERF135](#perf135) | `elem-of-map-over-any` | warning | memory | `iets-amplified` | yes | `elem val (map f xs)` allocates the entire mapped list before scanning instead of short-circuiting `builtins.any` |
| [PERF136](#perf136) | `nested-filter-over-and` | warning | memory | `iets-amplified` | yes | Nested `filter (x: p) (filter (x: q) xs)` allocates an intermediate list instead of fusing with `&&` |
| [PERF137](#perf137) | `nested-remove-attrs` | warning | memory | `iets-amplified` | yes | Nested `builtins.removeAttrs (builtins.removeAttrs s a) b` copies the attrset multiple times |
| [PERF138](#perf138) | `concat-lines-of-map-string` | info | memory | `iets-amplified` | yes | `lib.concatLines (map (x: "...") xs)` runs two `map` passes instead of single-pass `builtins.concatStringsSep ""` |
| [PERF139](#perf139) | `static-list-to-attrs-literal` | warning | memory | `both` | yes | `builtins.listToAttrs` on a static list of `{ name; value; }` literals instead of an attrset literal |
| [PERF140](#perf140) | `partition-single-side-over-filter` | warning | memory | `iets-amplified` | yes | `(lib.partition p xs).right` / `.wrong` builds two lists and discards half instead of `builtins.filter` |
| [PERF141](#perf141) | `redundant-has-prefix-suffix-before-remove` | warning | evaluation | `both` | yes | `if lib.hasPrefix p s then lib.removePrefix p s else s` checks the prefix/suffix twice |
| [PERF142](#perf142) | `if-has-attr-get-attr-over-or` | info | evaluation | `both` | yes | `if builtins.hasAttr k s then builtins.getAttr k s else default` performs two lookups instead of `s.${k} or default` |
| [PERF143](#perf143) | `static-split-string-literal` | warning | memory | `both` | yes | `lib.splitString` on static string literals runs double-pass regex splitting at evaluation time |
| [PERF144](#perf144) | `lib-to-list-known-type` | info | evaluation | `both` | yes | `lib.toList` on a literal list or provably non-list literal adds unnecessary pure-Nix branching |
| [PERF145](#perf145) | `optional-const-bool` | info | evaluation | `both` | yes | `lib.optional`/`optionals`/`optionalAttrs`/`optionalString` with constant `true`/`false` |
| [PERF146](#perf146) | `static-string-to-characters` | warning | memory | `both` | yes | `lib.stringToCharacters` on a static ASCII string allocates `genList` + N `substring` thunks |
| [PERF147](#perf147) | `find-first-index-static-enum` | warning | complexity | `both` | yes | `lib.lists.findFirstIndex` linearly scans a static string list instead of O(log n) attrset indexing |
| [PERF148](#perf148) | `static-to-lower-upper` | info | memory | `both` | yes | `lib.toLower` / `lib.toUpper` on a static string literal runs 26-entry `replaceStrings` at eval time |
| [PERF149](#perf149) | `chained-same-cond-optional-attrs` | warning | memory | `iets-amplified` | yes | Adjacent `lib.optionalAttrs` updates with the same condition allocate extra attrsets |
| [PERF150](#perf150) | `redundant-double-idempotent-call` | warning | memory | `both` | yes | Nested duplicate call to idempotent `lib` function (`flatten`, `toLower`, `toUpper`, `trim`, `cleanSource`) |
| [PERF151](#perf151) | `lib-merge-attrs-over-update` | info | evaluation | `both` | yes | `lib.mergeAttrs a b` invokes a curried pure-Nix wrapper instead of native `//` |
| [PERF152](#perf152) | `lib-replicate-over-genlist` | info | evaluation | `both` | yes | `lib.replicate n x` invokes a pure-Nix wrapper around `builtins.genList` |
| [PERF153](#perf153) | `lib-flip-full-application` | info | evaluation | `both` | yes | Fully applied `lib.flip f a b` allocates 3 curried closures just to swap arguments |
| [PERF154](#perf154) | `lib-id-const-applied` | info | evaluation | `both` | yes | Directly applied `lib.id x` or `lib.const x y` runs pure-Nix combinators for a no-op |
| [PERF155](#perf155) | `chained-same-cond-optionals` | warning | memory | `iets-amplified` | yes | Adjacent `lib.optionals` concatenations with the same condition allocate extra lists |
| [PERF156](#perf156) | `concat-lists-two-elem-literal` | info | memory | `both` | yes | `builtins.concatLists [ a b ]` allocates a wrapper list and thunks instead of `a ++ b` |
| [PERF157](#perf157) | `lib-min-max-in-loop` | info | evaluation | `both` | yes | `lib.min` / `lib.max` inside a traversal loop allocates curried closures per element |
| [PERF158](#perf158) | `static-lib-range-and-to-int` | info | memory | `both` | yes | `lib.range` or `lib.toInt` on constant literals computes static values at evaluation time |
| [PERF159](#perf159) | `lib-has-prefix-static-in-loop` | warning | evaluation | `both` | yes | `lib.hasPrefix "lit" s` inside a traversal loop allocates curried closures per element |
| [PERF160](#perf160) | `lib-concat-lines-small-literal` | info | memory | `both` | yes | `lib.concatLines` on an empty or small static string list allocates at evaluation time |
| [PERF161](#perf161) | `chained-same-cond-optional-string-lit` | warning | memory | `iets-amplified` | yes | Adjacent `lib.optionalString` static literals with the same condition concatenate extra strings |
| [PERF162](#perf162) | `lib-intersperse-and-reverse-literal` | info | memory | `both` | yes | `lib.intersperse` or `lib.reverseList` on a small literal list runs pure-Nix `genList` |
| [PERF163](#perf163) | `mk-if-const-bool` | info | nixos | `both` | yes | Constant-boolean `lib.mkIf true` or dead `lib.mkIf false` branch in `lib.mkMerge` |
| [PERF164](#perf164) | `lib-has-suffix-static-in-loop` | warning | evaluation | `both` | yes | `lib.hasSuffix "lit" s` inside a traversal loop allocates curried closures per element |
| [PERF165](#perf165) | `lib-has-infix-static-in-loop` | warning | evaluation | `both` | yes | `lib.hasInfix "lit" s` inside a traversal loop re-runs `escapeRegex` and curried closures per element |
| [PERF166](#perf166) | `filter-attrs-has-attr-over-intersect` | warning | complexity | `iets-amplified` | yes | `lib.filterAttrs` testing `other ? ${k}` / `hasAttr k other` instead of C++ `intersectAttrs`/`removeAttrs` |
| [PERF167](#perf167) | `gen-attrs-small-static-list` | warning | memory | `both` | yes | `lib.genAttrs` on a small static string list allocates `{ name; value; }` pairs and runs `listToAttrs` |
| [PERF168](#perf168) | `compose-many-extensions-trivial` | info | nixpkgs | `both` | yes | `lib.composeManyExtensions` on 0 or 1 overlay adds pure-Nix `foldr` wrapper overhead |
| [PERF169](#perf169) | `chained-package-override` | warning | nixpkgs | `both` | no | Chained `.overrideAttrs` or `.override` calls re-evaluate `mkDerivation` and hooks multiple times |
| [PERF170](#perf170) | `nested-inline-map` | warning | memory | `iets-amplified` | yes | Nested inline-lambda `map (y: ...) (map (x: ...) xs)` allocates an intermediate list |
| [PERF171](#perf171) | `nested-inline-map-attrs` | warning | memory | `iets-amplified` | yes | Nested inline-lambda `mapAttrs (k: v: ...) (mapAttrs (k: v: ...) s)` allocates an intermediate attrset |
| [PERF172](#perf172) | `static-literal-list-index` | info | memory | `both` | yes | `head`, `last`, or `elemAt` on a literal list allocates the full list to extract one element |
| [PERF173](#perf173) | `static-string-primop-fold` | info | memory | `both` | yes | `substring`, `replaceStrings`, or `fixedWidthString` on constant string literals computes at eval time |
| [PERF174](#perf174) | `static-attr-names-literal` | info | memory | `both` | yes | `builtins.attrNames` on a plain static attrset literal allocates an attrset to list known keys |
| [PERF175](#perf175) | `complementary-optional-pair` | warning | memory | `iets-amplified` | yes | Complementary `optionalAttrs`/`optionals`/`optionalString` pair on `c` and `!c` instead of `if ... then ... else ...` |
| [PERF176](#perf176) | `foldl-count-length` | warning | complexity | `both` | yes | `foldl' (acc: _: acc + 1) 0 xs` counts list elements in O(n) instead of O(1) `builtins.length` |
| [PERF177](#perf177) | `concat-strings-sep-of-optional` | info | evaluation | `both` | yes | `concatStringsSep sep (lib.optional c s)` allocates a singleton list for at most one string |
| [PERF178](#perf178) | `find-first-eq-literal-over-elem` | warning | evaluation | `both` | yes | `lib.findFirst (x: x == "lit") def xs` scans in pure Nix instead of C++ `builtins.elem` |
| [PERF179](#perf179) | `static-lib-versions-fold` | info | memory | `both` | yes | `lib.versions.major`/`minor`/`patch`/`majorMinor` on a constant version string runs at eval time |
| [PERF180](#perf180) | `elem-tiny-literal-list-in-loop` | warning | memory | `both` | yes | `builtins.elem` on a 2–3 element literal list inside a loop allocates a list per iteration |
| [PERF181](#perf181) | `map-attrs-to-list-filter-attrs-unused-value` | warning | memory | `iets-amplified` | yes | `mapAttrsToList` over `filterAttrs` when neither uses the value allocates two throwaway attrsets |
| [PERF182](#perf182) | `static-trim-and-empty-string-builders` | info | memory | `both` | yes | `lib.trim` on a static string or `makeBinPath`/`makeLibraryPath`/`escapeShellArgs` on `[ ]` |
| [PERF183](#perf183) | `filter-attrs-key-only-of-map-attrs` | warning | memory | `iets-amplified` | yes | Key-only `lib.filterAttrs` wrapping `builtins.mapAttrs` allocates thunks for dropped attributes |
| [PERF184](#perf184) | `filter-attrs-empty-check` | warning | memory | `iets-amplified` | yes | `lib.filterAttrs ... s == { }` allocates a filtered attrset just to test emptiness |
| [PERF185](#perf185) | `attr-path-dynamic-literal-list` | warning | evaluation | `both` | yes | `attrByPath`/`hasAttrByPath`/`getAttrFromPath`/`setAttrByPath` with a dynamic literal path list |
| [PERF186](#perf186) | `filter-attr-names-over-intersect` | warning | complexity | `iets-amplified` | yes | `filter (k: hasAttr k o) (attrNames s)` filters keys in Nix closures instead of C++ `intersectAttrs` |
| [PERF187](#perf187) | `imap0-unused-value` | warning | memory | `both` | yes | `lib.imap0 (i: _: ...)` allocates element-lookup thunks when the element value is unused |
| [PERF188](#perf188) | `concat-lists-of-literal-lists` | info | memory | `both` | yes | `concatLists` on nested literal lists allocates temporary inner lists |
| [PERF189](#perf189) | `static-remove-prefix-suffix` | info | memory | `both` | yes | Static or empty-affix `lib.removePrefix`/`removeSuffix`/`hasPrefix`/`hasSuffix`/`hasInfix` |
| [PERF190](#perf190) | `constant-predicate-list-quantifier` | info | evaluation | `both` | yes | Constant-predicate `any`/`all`/`count` or zero-count `lib.sublist` |
| [PERF191](#perf191) | `static-build-flag-helper` | info | nixpkgs | `both` | yes | Constant-argument `lib.cmakeBool`/`cmakeFeature`/`mesonBool`/`mesonEnable`/`mesonOption`/`enableFeature`/`withFeature` |
| [PERF192](#perf192) | `fileset-unions-trivial` | warning | memory | `both` | yes | `lib.fileset.unions` on 0 or 2 elements adds list/fold overhead over `empty` or `union` |
| [PERF193](#perf193) | `static-versions-pad-and-fixed-width` | info | memory | `both` | yes | Static `lib.versions.pad` or `lib.fixedWidthNumber` runs pure-Nix formatting at eval time |
| [PERF194](#perf194) | `static-drv-name-version-parse` | info | memory | `both` | yes | `lib.getName` / `lib.getVersion` on a constant string runs `parseDrvName` at eval time |
| [PERF195](#perf195) | `match-attrs-shallow-literal` | warning | evaluation | `both` | yes | `lib.matchAttrs` with a shallow literal pattern runs pure-Nix recursion instead of `?` / `==` |
| [PERF196](#perf196) | `lib-trivial-inline-helpers` | warning | evaluation | `both` | yes | Pure-Nix `lib.boolToYesNo`/`lib.mapNullable`/`lib.concat` wrapper overhead |
| [PERF197](#perf197) | `static-hex-and-end-slice-trivial` | info | memory | `both` | yes | Static `lib.toHexString`/`fromHexString` or zero-count `lib.takeEnd`/`dropEnd` |
| [PERF198](#perf198) | `trivial-unique-and-unique-strings` | info | memory | `both` | yes | Redundant `lib.unique` on 0–1 element literals or `lib.uniqueStrings` on already-unique lists |
| [PERF199](#perf199) | `identity-concat-map` | warning | memory | `both` | yes | Identity `concatMap (x: x)` / `concatMap lib.id` invokes closures instead of `builtins.concatLists` |
| [PERF200](#perf200) | `empty-collection-combinator` | info | memory | `both` | yes | Collection combinator (`genAttrs`/`filterAttrs`/`mapAttrsToList`/`foldl'`/`filter`/`concatMap`/`any`/`all`) on empty `[ ]` or `{ }` |
| [PERF201](#perf201) | `singleton-string-concat-strings-sep` | info | memory | `both` | yes | `concatStringsSep`/`concatStrings` on a single-element string list allocates a list unnecessarily |
| [PERF202](#perf202) | `deprecated-override-derivation` | warning | nixpkgs | `both` | no | Deprecated `lib.overrideDerivation` or no-op `.override { }` / `.overrideAttrs { }` duplicates derivation evaluation |
| [PERF203](#perf203) | `generators-to-json-wrapper` | info | evaluation | `both` | yes | `lib.generators.toJSON { } x` wraps `builtins.toJSON` in pure Nix |
| [PERF204](#perf204) | `static-escape-regex-xml` | info | memory | `both` | yes | Static `lib.escapeRegex` or `lib.escapeXML` runs pure-Nix escaping at eval time |
| [PERF205](#perf205) | `static-version-compare` | info | evaluation | `both` | yes | Static `lib.versionOlder` / `lib.versionAtLeast` on constant numeric versions |
| [PERF206](#perf206) | `empty-builtin-partition-sort-groupby` | info | memory | `both` | yes | Trivial `builtins.partition`/`groupBy` on `[ ]` or `builtins.sort` on 0–1 element literals |
| [PERF207](#perf207) | `static-show-attr-path` | info | memory | `both` | yes | `lib.showAttrPath` on a constant string list formats the path at eval time |
| [PERF208](#perf208) | `static-base-name-and-dir-of` | info | memory | `both` | yes | `builtins.baseNameOf` / `builtins.dirOf` on a constant path string |
| [PERF209](#perf209) | `static-to-json-and-typeof-literal` | info | memory | `both` | yes | Trivial `builtins.toJSON` on constants or `builtins.typeOf` on container literals |
| [PERF210](#perf210) | `unpinned-get-flake-and-trace-in-loop` | warning | evaluation | `both` | no | Unlocked remote `builtins.getFlake` or `builtins.trace` inside a traversal loop |
| [PERF211](#perf211) | `static-literal-list-slice` | info | memory | `both` | yes | Static `lib.take`/`lib.drop`/`lib.init` on a literal list runs `genList`/`elemAt` at eval time |
| [PERF212](#perf212) | `trivial-natural-sort-and-sort-on` | info | memory | `both` | yes | `lib.naturalSort` / `lib.sortOn` on a 0–1 element literal list |
| [PERF213](#perf213) | `empty-zip-attrs-and-shell-vars` | info | memory | `both` | yes | `lib.zipAttrs [ ]` / `lib.zipAttrsWith f [ ]` / `lib.toShellVars { }` on empty literals |
| [PERF214](#perf214) | `static-char-to-int` | info | memory | `both` | yes | `lib.strings.charToInt` on a constant ASCII character literal |
| [PERF215](#perf215) | `static-length-and-tail-literal-list` | info | memory | `both` | yes | `builtins.length` / `builtins.tail` on a literal list allocates the list unnecessarily |
| [PERF216](#perf216) | `static-attr-values-literal` | info | memory | `both` | yes | `builtins.attrValues` on a plain static attrset literal allocates a throwaway attrset |
| [PERF217](#perf217) | `static-has-attr-literal-set` | info | memory | `both` | yes | `?` or `builtins.hasAttr` on a plain static attrset literal allocates a throwaway attrset |
| [PERF218](#perf218) | `empty-gen-list-zero` | info | memory | `both` | yes | `builtins.genList f 0` invokes a primop only to return `[ ]` |
| [PERF219](#perf219) | `empty-recursive-attrset-ops` | info | memory | `both` | yes | Recursive attrset helpers on empty literals (`updateManyAttrsByPath [ ]`, `filterAttrsRecursive`/`mapAttrsRecursive` on `{ }`) |
| [PERF220](#perf220) | `static-escape-shell-arg-and-nix-id` | info | memory | `both` | yes | `lib.escapeShellArg` / `escapeNixIdentifier` / `escapeNixString` on a constant string literal |
| [PERF221](#perf221) | `static-sanitize-derivation-name` | info | memory | `both` | yes | `lib.strings.sanitizeDerivationName` on a constant string literal runs regex splitting at eval time |
| [PERF222](#perf222) | `filter-attrs-single-key-eq` | warning | algorithmic | `iets-amplified` | yes | `lib.filterAttrs (k: _: k == "key") s` scans all keys in O(n) instead of O(log n) lookup |
| [PERF223](#perf223) | `any-all-of-filter` | warning | evaluation | `iets-amplified` | yes | `any`/`all` over `filter` allocates an intermediate list instead of fusing into short-circuiting `builtins.any`/`builtins.all` |
| [PERF224](#perf224) | `static-normalize-path-and-empty-foldr` | info | memory | `both` | yes | `lib.strings.normalizePath` on a constant string or pure-Nix `foldr`/`foldl` on `[ ]` |
| [PERF225](#perf225) | `length-preserving-transform-empty-cmp` | warning | memory | `iets-amplified` | yes | Emptiness check on `map`/`reverseList`/`sort`/`unique`/`listToAttrs`/`mapAttrs` allocates a throwaway container |
| [PERF226](#perf226) | `empty-indexed-and-zip-combinators` | info | memory | `both` | yes | Empty-list `zipLists`/`zipListsWith`/`imap0`/`imap1`/`concatImapStrings`/`mutuallyExclusive` invokes pure-Nix closures needlessly |
| [PERF227](#perf227) | `static-split-version` | info | memory | `both` | yes | `builtins.splitVersion` on a constant version string allocates the token list at eval time |
| [PERF228](#perf228) | `loop-invariant-expensive-computation` | info | evaluation | `both` | no | Loop-invariant expensive computation inside a traversal callback is recomputed on every element |
| [PERF229](#perf229) | `repeated-pure-parse-call-in-file` | warning | io | `both` | no | Repeated `fromJSON`/`fromTOML`/`importJSON`/`importTOML` on the same input in one file |
| [PERF230](#perf230) | `cross-file-repeated-data-read` | info | io | `both` | no | Same local data file or directory read/parsed across multiple files in repository |
| [PERF231](#perf231) | `index-of-map-allocates-full-list` | warning | memory | `iets-amplified` | yes | `head`/`last`/`elemAt` over `map` allocates an entire mapped list only to extract one element |
| [PERF232](#perf232) | `empty-combinatorial-and-attr-helpers` | info | memory | `both` | yes | Empty-input `cartesianProduct`, `attrsToList { }`, or empty-dimension `crossLists` runs pure-Nix scaffolding needlessly |
| [PERF233](#perf233) | `foldl-strict-whnf-thunk-leak` | warning | memory | `iets-amplified` | no | `foldl'`/`foldlAttrs` container accumulator builds an O(n) unforced thunk tower (WHNF leak) |
| [PERF234](#perf234) | `let-deforestation-fusion` | info | memory | `iets-amplified` | yes | Single-use `let` binding allocates an intermediate collection before a fusable consumer (cross-`let` deforestation) |
| [PERF235](#perf235) | `closure-env-space-leak` | info | memory | `nix-boehm-gc` | no | Escaping closure in `let` pins an unreferenced heavy sibling binding in its lexical `Env` frame (C++ Nix Boehm GC) |
| [PERF236](#perf236) | `taint-repo-root-or-ifd` | warning | io | `both` | no | Abstract taint propagation detected indirect unfiltered repo-root `src` or hidden Import From Derivation (IFD) |
| [PERF237](#perf237) | `interprocedural-quadratic-fold` | error | complexity | `iets-amplified` | no | Inter-procedural quadratic fold via `let`-bound step helper (`++`, `//`, `+`, or `recursiveUpdate`) |
| [PERF238](#perf238) | `catamorphism-quantifier-concat-fusion` | warning | evaluation | `iets-amplified` | yes | `elem`/`any`/`all` over `concatLists`/`concatMap` flattens the entire list instead of short-circuiting per sublist |
| [PERF239](#perf239) | `egraph-multi-step-fusion` | warning | evaluation | `iets-amplified` | yes | Equality saturation (E-Graph) discovered a multi-step algebraic fusion or deforestation rewrite |
| [PERF240](#perf240) | `cross-file-interprocedural-quadratic-fold` | error | complexity | `iets-amplified` | no | Cross-file inter-procedural quadratic fold via imported step helper (`++`, `//`, `recursiveUpdate`) |
| [PERF241](#perf241) | `cross-file-unshared-heavy-module-call` | warning | io | `both` | no | Repeated parameterized `import` of a heavy I/O or JSON/TOML-parsing `.nix` module |
| [PERF242](#perf242) | `nixos-module-eager-top-level-io` | warning | io | `both` | no | NixOS module forces eager filesystem/JSON/TOML I/O unconditionally inside top-level `imports` |
