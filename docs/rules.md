# Static Lint Rules {#rules}

`nixperf lint` checks Nix files in a single parallel AST pass (>140 MiB/s) against **30 pathological Nix performance rules** (`PERF001`–`PERF030`), 15 of which support semantics-preserving deterministic auto-fixes via `nixperf lint -fix`.

| Rule | Slug | Severity | Category | Auto-Fix | Summary |
| --- | --- | --- | --- | --- | --- |
| [PERF001](#perf001) | `quadratic-list-concat` | error | complexity | yes | Quadratic list concatenation inside fold |
| [PERF002](#perf002) | `quadratic-attrset-update` | error | complexity | yes | Quadratic attribute set merge (`//`) inside fold |
| [PERF003](#perf003) | `quadratic-string-concat` | error | complexity | yes | Quadratic string concatenation inside fold |
| [PERF004](#perf004) | `quadratic-recursive-update` | error | complexity | no | Quadratic `lib.recursiveUpdate` inside fold |
| [PERF005](#perf005) | `elem-in-loop` | warning | complexity | no | Linear `elem` scan inside list/attrset traversal |
| [PERF006](#perf006) | `length-filter-check` | warning | evaluation | yes | Testing emptiness via `filter` instead of short-circuiting `builtins.any` |
| [PERF007](#perf007) | `head-of-filter` | warning | evaluation | no | `head (filter pred xs)` evaluates entire list instead of short-circuiting |
| [PERF008](#perf008) | `concat-lists-of-map` | warning | evaluation | yes | `concatLists (map f xs)` can be fused into `builtins.concatMap` |
| [PERF009](#perf009) | `attr-names-elem-lookup` | warning | complexity | yes | `elem k (attrNames s)` allocates all keys and scans linearly |
| [PERF010](#perf010) | `map-attrs-via-list-to-attrs` | warning | evaluation | yes | Rebuilding an attrset via `listToAttrs (map ... (attrNames s))` instead of `builtins.mapAttrs` |
| [PERF011](#perf011) | `empty-attrset-via-attrnames` | warning | evaluation | yes | Checking empty attrset via `attrNames` allocates all keys |
| [PERF012](#perf012) | `gen-list-elem-at` | warning | evaluation | yes | `genList (i: ... elemAt xs i ...) (length xs)` instead of `builtins.map` |
| [PERF013](#perf013) | `lazy-foldr-accumulator` | warning | memory | yes | Lazy `foldr` used for strict numeric reduction |
| [PERF014](#perf014) | `repeated-import-nixpkgs` | error | nixpkgs | no | Repeated or per-call `import nixpkgs` instantiation |
| [PERF015](#perf015) | `repeated-pkgs-extend` | error | nixpkgs | no | Chained or repeated `pkgs.extend` / `pkgs.appendOverlays` re-evaluates Nixpkgs |
| [PERF016](#perf016) | `unfiltered-root-path` | warning | io | no | Unfiltered `./.` root path copied directly into Nix store |
| [PERF017](#perf017) | `import-from-derivation` | warning | io | no | Potential Import From Derivation (IFD) |
| [PERF018](#perf018) | `expensive-with-scope` | warning | scope | no | Nested or wide `with` scope degrades lookup performance and GC |
| [PERF019](#perf019) | `unnecessary-rec` | info | memory | yes | Unnecessary `rec` attribute set with no self-references |
| [PERF020](#perf020) | `root-read-dir` | warning | io | no | `builtins.readDir` called on repository or parent root (`./.` or `../.`) |
| [PERF021](#perf021) | `loop-invariant-io-in-lambda` | warning | io | no | Constant-path I/O or import inside lambda body |
| [PERF022](#perf022) | `mkderivation-rec` | info | nixpkgs | no | `mkDerivation rec { ... }` instead of `finalAttrs:` fixed-point |
| [PERF023](#perf023) | `lib-flatten-over-concat` | warning | evaluation | yes | Pure-Nix `lib.flatten` used where native `builtins.concatMap` or `builtins.concatLists` suffices |
| [PERF024](#perf024) | `chained-replace-strings` | info | evaluation | no | Nested `builtins.replaceStrings` calls allocate intermediate strings |
| [PERF025](#perf025) | `recursive-tail` | warning | complexity | no | Recursive `tail` copies the remaining list array on every step |
| [PERF026](#perf026) | `lazy-foldl` | warning | memory | no | Pure-Nix lazy `foldl` allocates an O(n) thunk chain |
| [PERF027](#perf027) | `length-empty-list-check` | info | evaluation | no | Checking list emptiness via `length xs == 0` instead of `xs == []` |
| [PERF028](#perf028) | `foldl-boolean-or-and` | warning | evaluation | yes | `foldl'` with `||`/`&&` evaluates all elements instead of short-circuiting |
| [PERF029](#perf029) | `redundant-map-attr-names-get-attr` | warning | evaluation | yes | `map (k: s.${k}) (attrNames s)` allocates keys and looks up every attribute instead of `builtins.attrValues` |
| [PERF030](#perf030) | `map-attrs-to-list-unused-key` | warning | memory | yes | `mapAttrsToList` / `attrValues (mapAttrs ...)` discards the key and allocates a throwaway attrset |
