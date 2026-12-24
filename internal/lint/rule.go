package lint

import (
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// Severity indicates how severe a lint finding is.
type Severity int

const (
	SeverityInfo Severity = iota + 1
	SeverityWarning
	SeverityError
)

func (s Severity) String() string {
	switch s {
	case SeverityError:
		return "error"
	case SeverityWarning:
		return "warning"
	case SeverityInfo:
		return "info"
	default:
		return "unknown"
	}
}

func (s Severity) MarshalJSON() ([]byte, error) {
	return []byte(`"` + s.String() + `"`), nil
}

func ParseSeverity(str string) (Severity, bool) {
	switch strings.ToLower(strings.TrimSpace(str)) {
	case "error", "err":
		return SeverityError, true
	case "warning", "warn":
		return SeverityWarning, true
	case "info", "note":
		return SeverityInfo, true
	default:
		return 0, false
	}
}

// TextEdit replaces byte range [Start, End) with Replacement.
type TextEdit struct {
	Start       int    `json:"start"`
	End         int    `json:"end"`
	Replacement string `json:"replacement"`
}

// Fix represents a deterministic source rewrite for a diagnostic.
type Fix struct {
	Title string     `json:"title"`
	Safe  bool       `json:"safe"`
	Edits []TextEdit `json:"edits"`
}

// DocsBaseURL is the published documentation root for nixperf (generated with mmdoc).
const DocsBaseURL = "https://ryantm.github.io/nixperf"

// RuleDocURL returns the documentation webpage URL explaining a lint rule (e.g. PERF001).
func RuleDocURL(id string) string {
	return DocsBaseURL + "/rules/" + strings.ToLower(strings.TrimSpace(id)) + "/"
}

// Diagnostic represents a single lint finding in a Nix file.
type Diagnostic struct {
	File       string        `json:"file"`
	RuleID     string        `json:"rule_id"`
	RuleName   string        `json:"rule_name"`
	Category   string        `json:"category"`
	Severity   Severity      `json:"severity"`
	Line       int           `json:"line"`
	Col        int           `json:"col"`
	EndLine    int           `json:"end_line"`
	EndCol     int           `json:"end_col"`
	Span       nixparse.Span `json:"span"`
	Message    string        `json:"message"`
	Impact     string        `json:"impact"`
	Suggestion string        `json:"suggestion"`
	DocsURL    string        `json:"docs_url,omitempty"`
	Snippet    string        `json:"snippet,omitempty"`
	Fix        *Fix          `json:"fix,omitempty"`
}

// RuleMeta documents a lint rule for help output, SARIF, and filtering.
type RuleMeta struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Title       string   `json:"title"`
	Severity    Severity `json:"severity"`
	Category    string   `json:"category"`
	AutoFixable bool     `json:"auto_fixable"`
	DocsURL     string   `json:"docs_url"`
	Summary     string   `json:"summary"`
	Impact      string   `json:"impact"`
	FixGuide    string   `json:"fix_guide"`
	BadExample  string   `json:"bad_example"`
	GoodExample string   `json:"good_example"`
}

var catalog = []RuleMeta{
	{
		ID:          "PERF001",
		Name:        "quadratic-list-concat",
		Title:       "Quadratic list concatenation inside fold",
		Severity:    SeverityError,
		Category:    "complexity",
		AutoFixable: true,
		Summary:     "Accumulating a list with `++` inside `foldl'`/`foldl`/`foldr` copies the entire prefix array on every step.",
		Impact:      "O(n^2) CPU time and O(n^2) GC allocations (`list.concats` and `list.bytes` explode).",
		FixGuide:    "Replace with `builtins.map` or `builtins.concatMap` (or `builtins.concatLists`), which allocate in O(n).",
		BadExample:  `builtins.foldl' (acc: x: acc ++ [ (f x) ]) [] xs`,
		GoodExample: `builtins.map (x: f x) xs`,
	},
	{
		ID:          "PERF002",
		Name:        "quadratic-attrset-update",
		Title:       "Quadratic attribute set merge (`//`) inside fold",
		Severity:    SeverityError,
		Category:    "complexity",
		AutoFixable: true,
		Summary:     "Accumulating an attribute set with `//` inside a fold copies growing sorted binding arrays on every iteration.",
		Impact:      "O(n^2) bindings copied (`nrOpUpdateValuesCopied`) and heavy GC churn.",
		FixGuide:    "Use `lib.mergeAttrsList` (O(n log n) binary merge preserving last-wins precedence) or `builtins.listToAttrs` when keys are unique.",
		BadExample:  `builtins.foldl' (acc: x: acc // x) {} listOfSets`,
		GoodExample: `lib.mergeAttrsList listOfSets`,
	},
	{
		ID:          "PERF003",
		Name:        "quadratic-string-concat",
		Title:       "Quadratic string concatenation inside fold",
		Severity:    SeverityError,
		Category:    "complexity",
		AutoFixable: true,
		Summary:     "Concatenating strings with `+` or interpolation inside a fold reallocates and copies the entire string each step.",
		Impact:      "O(n^2) memory copies and repeated string-context merges.",
		FixGuide:    "Use `builtins.concatStringsSep` (or `lib.concatMapStringsSep`) to compute total length once in C++.",
		BadExample:  `builtins.foldl' (acc: x: acc + x) "" xs`,
		GoodExample: `builtins.concatStringsSep "" xs`,
	},
	{
		ID:          "PERF004",
		Name:        "quadratic-recursive-update",
		Title:       "Quadratic `lib.recursiveUpdate` inside fold",
		Severity:    SeverityError,
		Category:    "complexity",
		AutoFixable: false,
		Summary:     "Folding `lib.recursiveUpdate` over a list recursively clones nested attrsets on every iteration.",
		Impact:      "O(n^2 * depth) attrset and thunk allocations.",
		FixGuide:    "Use `lib.mkMerge` in NixOS/HM modules, `lib.zipAttrsWith`, or a balanced binary merge.",
		BadExample:  `builtins.foldl' lib.recursiveUpdate {} modules`,
		GoodExample: `lib.mkMerge modules`,
	},
	{
		ID:          "PERF005",
		Name:        "elem-in-loop",
		Title:       "Linear `elem` scan inside list/attrset traversal",
		Severity:    SeverityWarning,
		Category:    "complexity",
		AutoFixable: false,
		Summary:     "Calling `builtins.elem` or `lib.elem` inside `filter`/`map`/`concatMap`/`foldl'`/`any`/`all` performs an O(m) scan per element.",
		Impact:      "O(n * m) evaluation time on large collections.",
		FixGuide:    "Build a lookup attrset once with `builtins.listToAttrs` (or `lib.genAttrs list (_: true)`) and check `set ? ${x}` in O(log m), or use `builtins.intersectAttrs`/`builtins.removeAttrs`.",
		BadExample:  `builtins.filter (x: builtins.elem x allowed) items`,
		GoodExample: `let allowedSet = builtins.listToAttrs (map (k: { name = k; value = true; }) allowed); in builtins.filter (x: allowedSet ? ${x}) items`,
	},
	{
		ID:          "PERF006",
		Name:        "length-filter-check",
		Title:       "Testing emptiness via `filter` instead of short-circuiting `builtins.any`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "`builtins.length (builtins.filter pred xs) == 0` (or `> 0`, `!= 0`, `filter pred xs == []`) evaluates `pred` for every element and allocates a filtered list.",
		Impact:      "Unnecessary O(n) evaluation and list allocation instead of O(1) best-case short-circuiting.",
		FixGuide:    "Use `builtins.any pred xs` or `!(builtins.any pred xs)`.",
		BadExample:  `builtins.length (builtins.filter (x: x > 10) xs) > 0`,
		GoodExample: `builtins.any (x: x > 10) xs`,
	},
	{
		ID:          "PERF007",
		Name:        "head-of-filter",
		Title:       "`head (filter pred xs)` evaluates entire list instead of short-circuiting",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: false,
		Summary:     "Calling `builtins.head (builtins.filter pred xs)` filters the entire list and allocates all matches just to take the first element.",
		Impact:      "Evaluates all elements unnecessarily and allocates intermediate list.",
		FixGuide:    "For expensive predicates or many matches, use `lib.findFirst pred (throw \"not found\") xs` (or an indexed recursive helper). Note: for trivial O(1) predicates, C++ `builtins.filter` can outperform pure-Nix `lib.findFirst`.",
		BadExample:  `builtins.head (builtins.filter (x: x.name == target) items)`,
		GoodExample: `lib.findFirst (x: x.name == target) (throw "not found") items`,
	},
	{
		ID:          "PERF008",
		Name:        "concat-lists-of-map",
		Title:       "`concatLists (map f xs)` can be fused into `builtins.concatMap`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "`builtins.concatLists (map f xs)` allocates an intermediate list of lists before flattening.",
		Impact:      "Extra list allocations and GC pressure compared to the native single-pass `builtins.concatMap` primop.",
		FixGuide:    "Replace with `builtins.concatMap f xs`.",
		BadExample:  `builtins.concatLists (builtins.map f xs)`,
		GoodExample: `builtins.concatMap f xs`,
	},
	{
		ID:          "PERF009",
		Name:        "attr-names-elem-lookup",
		Title:       "`elem k (attrNames s)` allocates all keys and scans linearly",
		Severity:    SeverityWarning,
		Category:    "complexity",
		AutoFixable: true,
		Summary:     "Checking key membership via `builtins.elem k (builtins.attrNames s)` allocates an O(n) key list and scans linearly.",
		Impact:      "O(n) time and O(n) allocations vs O(log n) zero-allocation binary search on sorted bindings.",
		FixGuide:    "Replace with `builtins.hasAttr k s` (or `s ? ${k}`).",
		BadExample:  `builtins.elem key (builtins.attrNames set)`,
		GoodExample: `builtins.hasAttr key set`,
	},
	{
		ID:          "PERF010",
		Name:        "map-attrs-via-list-to-attrs",
		Title:       "Rebuilding an attrset via `listToAttrs (map ... (attrNames s))` instead of `builtins.mapAttrs`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "Mapping over `builtins.attrNames` into `{ name; value; }` records and calling `builtins.listToAttrs` allocates keys, N temporary attrsets, and re-sorts bindings.",
		Impact:      "3x–5x memory allocations and O(n log n) re-sorting vs native O(n) `builtins.mapAttrs`.",
		FixGuide:    "Use `builtins.mapAttrs (k: v: ...) set` directly.",
		BadExample:  `builtins.listToAttrs (map (k: { name = k; value = f set.${k}; }) (builtins.attrNames set))`,
		GoodExample: `builtins.mapAttrs (k: v: f v) set`,
	},
	{
		ID:          "PERF011",
		Name:        "empty-attrset-via-attrnames",
		Title:       "Checking empty attrset via `attrNames` allocates all keys",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "`builtins.length (builtins.attrNames s) == 0` or `builtins.attrNames s == []` allocates a list of every attribute name in `s`.",
		Impact:      "O(n) allocation vs O(1) zero-allocation comparison `s == {}`.",
		FixGuide:    "Replace with `s == {}` or `s != {}`.",
		BadExample:  `builtins.length (builtins.attrNames attrs) == 0`,
		GoodExample: `attrs == {}`,
	},
	{
		ID:          "PERF012",
		Name:        "gen-list-elem-at",
		Title:       "`genList (i: ... elemAt xs i ...) (length xs)` instead of `builtins.map`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "Iterating a list by index with `genList` + `elemAt` creates index thunks and repeated bounds-checked lookups when the index is only used to index `xs`.",
		Impact:      "Extra thunks and primop calls per element compared to direct `builtins.map`.",
		FixGuide:    "Use `builtins.map (x: ...) xs`.",
		BadExample:  `builtins.genList (i: f (builtins.elemAt xs i)) (builtins.length xs)`,
		GoodExample: `builtins.map (x: f x) xs`,
	},
	{
		ID:          "PERF013",
		Name:        "lazy-foldr-accumulator",
		Title:       "Lazy `foldr` used for strict numeric reduction",
		Severity:    SeverityWarning,
		Category:    "memory",
		AutoFixable: true,
		Summary:     "Using `lib.foldr` for numeric reduction (`+`, `*`) constructs an O(n) chain of nested thunks before forcing.",
		Impact:      "O(n) thunk memory and potential stack overflow on large lists.",
		FixGuide:    "Use strict `builtins.foldl'` which evaluates the accumulator eagerly in O(1) stack.",
		BadExample:  `lib.foldr (x: acc: x + acc) 0 nums`,
		GoodExample: `builtins.foldl' (acc: x: acc + x) 0 nums`,
	},
	{
		ID:          "PERF014",
		Name:        "repeated-import-nixpkgs",
		Title:       "Repeated or per-call `import nixpkgs` instantiation",
		Severity:    SeverityError,
		Category:    "nixpkgs",
		AutoFixable: false,
		Summary:     "Importing `nixpkgs` inside a lambda/map or multiple times in a file evaluates separate full Nixpkgs fixpoints.",
		Impact:      "50–250 MiB RSS and 200–1000ms CPU per redundant Nixpkgs instantiation.",
		FixGuide:    "Instantiate `pkgs` once at the top level (e.g., flake/entry point) and pass `pkgs` down as an argument.",
		BadExample:  `map (pkg: (import nixpkgs { inherit system; }).${pkg}) names`,
		GoodExample: `let pkgs = import nixpkgs { inherit system; }; in map (pkg: pkgs.${pkg}) names`,
	},
	{
		ID:          "PERF015",
		Name:        "repeated-pkgs-extend",
		Title:       "Chained or repeated `pkgs.extend` / `pkgs.appendOverlays` re-evaluates Nixpkgs",
		Severity:    SeverityError,
		Category:    "nixpkgs",
		AutoFixable: false,
		Summary:     "Each `pkgs.extend` or `pkgs.appendOverlays` call re-evaluates the entire Nixpkgs fixpoint.",
		Impact:      "100–300 MiB RSS and hundreds of milliseconds per extra `extend` call.",
		FixGuide:    "Compose overlays once with `lib.composeManyExtensions` or pass all overlays into `import nixpkgs { overlays = [ ... ]; }`.",
		BadExample:  `(pkgs.extend overlayA).extend overlayB`,
		GoodExample: `pkgs.extend (lib.composeExtensions overlayA overlayB)`,
	},
	{
		ID:          "PERF016",
		Name:        "unfiltered-root-path",
		Title:       "Unfiltered `./.` root path copied directly into Nix store",
		Severity:    SeverityWarning,
		Category:    "io",
		AutoFixable: false,
		Summary:     "Assigning `src = ./.;` or interpolating `\"${./.}\"` copies the entire directory tree (including `.git`, `target`, `result`, `node_modules`) into the store on every change.",
		Impact:      "Heavy disk I/O, hashing latency during evaluation, and frequent cache invalidation.",
		FixGuide:    "Filter sources with `lib.fileset.toSource`, `lib.cleanSource ./.`, or `builtins.path { path = ./.; filter = ...; }`.",
		BadExample:  `stdenv.mkDerivation { name = "app"; src = ./.; }`,
		GoodExample: `stdenv.mkDerivation { name = "app"; src = lib.cleanSource ./.; }`,
	},
	{
		ID:          "PERF017",
		Name:        "import-from-derivation",
		Title:       "Potential Import From Derivation (IFD)",
		Severity:    SeverityWarning,
		Category:    "io",
		AutoFixable: false,
		Summary:     "Reading or importing from a derivation (`readFile`, `readDir`, `import`, `pathExists` on `runCommand`/`writeText`/`mkDerivation`/`fetchurl`) pauses evaluation to run a build.",
		Impact:      "10x–1000x evaluation latency spikes, blocks parallel evaluation, and fails pure flake checks.",
		FixGuide:    "Compute purely in Nix, commit generated metadata, or move file inspection to build time.",
		BadExample:  `builtins.fromJSON (builtins.readFile (pkgs.runCommand "gen" {} "echo '{}' > $out"))`,
		GoodExample: `builtins.fromJSON (builtins.readFile ./generated.json)`,
	},
	{
		ID:          "PERF018",
		Name:        "expensive-with-scope",
		Title:       "Nested or wide `with` scope degrades lookup performance and GC",
		Severity:    SeverityWarning,
		Category:    "scope",
		AutoFixable: false,
		Summary:     "Nested `with` expressions or `with` wrapping large scopes/lambdas force dynamic runtime attribute lookups (`nrLookups`) and pin entire attrsets (like `pkgs`) in closure environments.",
		Impact:      "Slower variable lookup and higher retained memory across closures.",
		FixGuide:    "Use explicit `let inherit (pkgs) a b c; in ...` or qualified `pkgs.foo` references.",
		BadExample:  `with pkgs; with lib; { ... }`,
		GoodExample: `let inherit (pkgs) hello; inherit (lib) mkIf; in { ... }`,
	},
	{
		ID:          "PERF019",
		Name:        "unnecessary-rec",
		Title:       "Unnecessary `rec` attribute set with no self-references",
		Severity:    SeverityInfo,
		Category:    "memory",
		AutoFixable: true,
		Summary:     "A `rec { ... }` attribute set whose bindings do not reference any sibling attribute allocates a recursive environment frame unnecessarily.",
		Impact:      "Extra closure environment allocations (`envs.bytes`) and tighter GC retention.",
		FixGuide:    "Remove the `rec` keyword.",
		BadExample:  `rec { a = 1; b = 2; }`,
		GoodExample: `{ a = 1; b = 2; }`,
	},
	{
		ID:          "PERF020",
		Name:        "root-read-dir",
		Title:       "`builtins.readDir` called on repository or parent root (`./.` or `../.`)",
		Severity:    SeverityWarning,
		Category:    "io",
		AutoFixable: false,
		Summary:     "Calling `builtins.readDir` on `./.` or `../.` enumerates every top-level entry and invalidates evaluation cache when unrelated root files change.",
		Impact:      "Filesystem stat overhead, extra symbol/attr allocations, and frequent eval-cache misses.",
		FixGuide:    "Scope `builtins.readDir` to a dedicated subdirectory (e.g. `./modules` or `./pkgs`).",
		BadExample:  `builtins.readDir ./.`,
		GoodExample: `builtins.readDir ./modules`,
	},
	{
		ID:          "PERF021",
		Name:        "loop-invariant-io-in-lambda",
		Title:       "Constant-path I/O or import inside lambda body",
		Severity:    SeverityWarning,
		Category:    "io",
		AutoFixable: false,
		Summary:     "Calling `readFile`, `fromJSON`, `fromTOML`, `readDir`, or `import` on a constant path inside a lambda re-executes on every invocation because Nix performs no loop-invariant hoisting.",
		Impact:      "Repeated file parsing, JSON/TOML decoding, and memory allocation on every function call.",
		FixGuide:    "Hoist the constant `readFile`/`fromJSON`/`import` into a `let` binding outside the lambda.",
		BadExample:  `map (k: (builtins.fromJSON (builtins.readFile ./data.json)).${k}) keys`,
		GoodExample: `let data = builtins.fromJSON (builtins.readFile ./data.json); in map (k: data.${k}) keys`,
	},
	{
		ID:          "PERF022",
		Name:        "mkderivation-rec",
		Title:       "`mkDerivation rec { ... }` instead of `finalAttrs:` fixed-point",
		Severity:    SeverityInfo,
		Category:    "nixpkgs",
		AutoFixable: false,
		Summary:     "Using `rec { ... }` with `mkDerivation` allocates recursive closure environments and hinders clean `overrideAttrs` laziness.",
		Impact:      "Extra recursive `Env` overhead and redundant evaluation on overrides.",
		FixGuide:    "Use `stdenv.mkDerivation (finalAttrs: { ... })` and reference `finalAttrs.version` etc.",
		BadExample:  `stdenv.mkDerivation rec { pname = "foo"; version = "1.0"; src = fetchFromGitHub { rev = "v${version}"; }; }`,
		GoodExample: `stdenv.mkDerivation (finalAttrs: { pname = "foo"; version = "1.0"; src = fetchFromGitHub { rev = "v${finalAttrs.version}"; }; })`,
	},
	{
		ID:          "PERF023",
		Name:        "lib-flatten-over-concat",
		Title:       "Pure-Nix `lib.flatten` used where native `builtins.concatMap` or `builtins.concatLists` suffices",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "`lib.flatten` recursively walks every element in pure Nix checking `isList`, whereas `builtins.concatMap` and `builtins.concatLists` are native C++ primops.",
		Impact:      "10x–50x slower evaluation and far more thunks than `builtins.concatMap`/`builtins.concatLists`.",
		FixGuide:    "Use `builtins.concatMap` for `lib.flatten (map (x: [ ... ]) xs)` or `builtins.concatLists` for single-level list-of-lists.",
		BadExample:  `lib.flatten (map (x: [ x (x + 1) ]) xs)`,
		GoodExample: `builtins.concatMap (x: [ x (x + 1) ]) xs`,
	},
	{
		ID:          "PERF024",
		Name:        "chained-replace-strings",
		Title:       "Nested `builtins.replaceStrings` calls allocate intermediate strings",
		Severity:    SeverityInfo,
		Category:    "evaluation",
		AutoFixable: false,
		Summary:     "Nesting `builtins.replaceStrings` allocates and scans a fresh string at each layer.",
		Impact:      "Extra string allocations and repeated linear scans over large texts.",
		FixGuide:    "When replacement patterns do not chain into each other, combine into a single `builtins.replaceStrings [a c] [b d] s` call.",
		BadExample:  `builtins.replaceStrings ["a"] ["x"] (builtins.replaceStrings ["b"] ["y"] s)`,
		GoodExample: `builtins.replaceStrings ["a" "b"] ["x" "y"] s`,
	},
	{
		ID:          "PERF025",
		Name:        "recursive-tail",
		Title:       "Recursive `tail` copies the remaining list array on every step",
		Severity:    SeverityWarning,
		Category:    "complexity",
		AutoFixable: false,
		Summary:     "Calling `builtins.tail` or `tail` inside a recursive function copies an O(n) contiguous pointer array on every recursive call (Nix lists are arrays, not cons-cells).",
		Impact:      "O(n^2) list element copies and O(n) evaluator stack depth.",
		FixGuide:    "Pass an integer index and read elements via `builtins.elemAt list i`, or use `builtins.foldl'`/`builtins.genList`/`builtins.map`.",
		BadExample:  `let go = xs: if xs == [] then 0 else head xs + go (tail xs); in go list`,
		GoodExample: `builtins.foldl' (acc: x: acc + x) 0 list`,
	},
	{
		ID:          "PERF026",
		Name:        "lazy-foldl",
		Title:       "Pure-Nix lazy `foldl` allocates an O(n) thunk chain",
		Severity:    SeverityWarning,
		Category:    "memory",
		AutoFixable: false,
		Summary:     "`lib.foldl` is implemented in pure Nix using recursive indexing and builds an O(n) chain of nested thunks before forcing.",
		Impact:      "High thunk memory, risk of stack overflow, and pure-Nix dispatch overhead vs native C++ `builtins.foldl'`.",
		FixGuide:    "Use strict native `builtins.foldl'` unless you specifically depend on lazy accumulator short-circuiting.",
		BadExample:  `lib.foldl (acc: x: acc + x) 0 xs`,
		GoodExample: `builtins.foldl' (acc: x: acc + x) 0 xs`,
	},
	{
		ID:          "PERF027",
		Name:        "length-empty-list-check",
		Title:       "Checking list emptiness via `length xs == 0` instead of `xs == []`",
		Severity:    SeverityInfo,
		Category:    "evaluation",
		AutoFixable: false,
		Summary:     "Testing `builtins.length xs == 0` (or `!= 0`, `> 0`, `>= 1`) invokes the `length` primop instead of direct empty-list comparison.",
		Impact:      "Unnecessary primop call and thunk overhead in hot paths.",
		FixGuide:    "Use `xs == [ ]` or `xs != [ ]` when `xs` is known to be a list.",
		BadExample:  `builtins.length xs == 0`,
		GoodExample: `xs == [ ]`,
	},
	{
		ID:          "PERF028",
		Name:        "foldl-boolean-or-and",
		Title:       "`foldl'` with `||`/`&&` evaluates all elements instead of short-circuiting",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "Using `foldl'` with `||`/`lib.or` or `&&`/`lib.and` strictly forces every list element even after the boolean result is already decided.",
		Impact:      "Wasted O(n) evaluations instead of O(1) best-case short-circuiting.",
		FixGuide:    "Replace with `builtins.any` (for `||`) or `builtins.all` (for `&&`).",
		BadExample:  `builtins.foldl' (acc: x: acc || x) false flags`,
		GoodExample: `builtins.any (x: x) flags`,
	},
	{
		ID:          "PERF029",
		Name:        "redundant-map-attr-names-get-attr",
		Title:       "`map (k: s.${k}) (attrNames s)` allocates keys and looks up every attribute instead of `builtins.attrValues`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "Mapping `k: s.${k}` (or `builtins.getAttr k s`) over `builtins.attrNames s` allocates a key list and performs N binary searches instead of calling native `builtins.attrValues s`.",
		Impact:      "O(n log n) lookups + key list allocation vs single-pass O(n) C++ `builtins.attrValues`.",
		FixGuide:    "Replace with `builtins.attrValues s`.",
		BadExample:  `builtins.map (k: s.${k}) (builtins.attrNames s)`,
		GoodExample: `builtins.attrValues s`,
	},
	{
		ID:          "PERF030",
		Name:        "map-attrs-to-list-unused-key",
		Title:       "`mapAttrsToList` / `attrValues (mapAttrs ...)` discards the key and allocates a throwaway attrset",
		Severity:    SeverityWarning,
		Category:    "memory",
		AutoFixable: true,
		Summary:     "`lib.mapAttrsToList (_: v: expr) s` (or `attrValues (mapAttrs (_: v: expr) s)`) constructs a brand-new intermediate attrset of size N and immediately discards it.",
		Impact:      "Unnecessary O(n) attrset binding allocation and GC churn.",
		FixGuide:    "Replace with `builtins.map (v: expr) (builtins.attrValues s)`.",
		BadExample:  `lib.mapAttrsToList (_: v: v.name) pkgsSet`,
		GoodExample: `builtins.map (v: v.name) (builtins.attrValues pkgsSet)`,
	},
	{
		ID:          "PERF031",
		Name:        "filter-attrs-remove-attrs",
		Title:       "`filterAttrs` excluding keys by name instead of native `builtins.removeAttrs`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "Using pure-Nix `lib.filterAttrs` to exclude keys (`k != key`, `!(elem k keys)`, or `!(other ? ${k})`) allocates `attrNames`, per-key lists, `{ name; value; }` records, and re-sorts via `listToAttrs`.",
		Impact:      "2x–4x higher memory allocation and 70%–95% more thunks than single-pass C++ `builtins.removeAttrs`.",
		FixGuide:    "Replace with `builtins.removeAttrs s [ key ]`, `builtins.removeAttrs s keys`, or `builtins.removeAttrs s (builtins.attrNames other)`.",
		BadExample:  `lib.filterAttrs (n: _: n != "default.nix") entries`,
		GoodExample: `builtins.removeAttrs entries [ "default.nix" ]`,
	},
	{
		ID:          "PERF032",
		Name:        "filter-attrs-intersect-attrs",
		Title:       "`filterAttrs` selecting keys present in another set/list instead of `builtins.intersectAttrs`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "Using pure-Nix `lib.filterAttrs` to keep only keys present in `other` (`other ? ${k}` / `hasAttr k other`) or `keys` (`elem k keys`) rebuilds the attrset in pure Nix instead of using native C++ `builtins.intersectAttrs`.",
		Impact:      "60%–70% higher allocations and 80%–95% more thunks than `builtins.intersectAttrs` (and O(n * m) when using `elem k keys`).",
		FixGuide:    "Use `builtins.intersectAttrs other s` (preserves values from `s`), or `builtins.intersectAttrs (builtins.listToAttrs (builtins.map (name: { inherit name; value = null; }) keys)) s`.",
		BadExample:  `lib.filterAttrs (k: _: allowed ? ${k}) attrs`,
		GoodExample: `builtins.intersectAttrs allowed attrs`,
	},
	{
		ID:          "PERF033",
		Name:        "attr-values-or-names-of-filter-attrs",
		Title:       "`attrValues`/`attrNames` over `filterAttrs` allocates a throwaway intermediate attrset",
		Severity:    SeverityWarning,
		Category:    "memory",
		AutoFixable: true,
		Summary:     "`attrValues (filterAttrs (_: v: pred) s)` and `attrNames (filterAttrs (k: _: pred) s)` build a brand-new attrset in pure Nix and immediately discard it.",
		Impact:      "~50%–60% extra memory allocations and 50%–95% more thunks vs native `builtins.filter` over `builtins.attrValues`/`builtins.attrNames`.",
		FixGuide:    "Replace with `builtins.filter (v: pred) (builtins.attrValues s)` or `builtins.filter (k: pred) (builtins.attrNames s)`.",
		BadExample:  `builtins.attrValues (lib.filterAttrs (_: v: lib.isDerivation v) pkgs)`,
		GoodExample: `builtins.filter (v: lib.isDerivation v) (builtins.attrValues pkgs)`,
	},
	{
		ID:          "PERF034",
		Name:        "map-attrs-prime-same-key",
		Title:       "`lib.mapAttrs'` keeping the same attribute name instead of native `builtins.mapAttrs`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "`lib.mapAttrs' (k: v: lib.nameValuePair k expr) s` allocates N `{ name; value; }` attrsets and re-sorts bindings with `listToAttrs` even though keys do not change.",
		Impact:      "~65% extra GC allocations and 80%–95% more thunks than direct C++ `builtins.mapAttrs`.",
		FixGuide:    "Replace with `builtins.mapAttrs (k: v: expr) s`.",
		BadExample:  `lib.mapAttrs' (k: v: lib.nameValuePair k (f v)) attrs`,
		GoodExample: `builtins.mapAttrs (k: v: f v) attrs`,
	},
	{
		ID:          "PERF035",
		Name:        "gen-attrs-of-attr-names",
		Title:       "`lib.genAttrs (attrNames s) ...` rebuilds attrset via `listToAttrs` instead of `builtins.mapAttrs`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "`lib.genAttrs (builtins.attrNames s) (k: ...)` allocates a key list, N `{ name; value; }` records, repeated `s.${k}` lookups, and re-sorts bindings via `listToAttrs`.",
		Impact:      "~50%–58% extra GC allocations and 80%–95% more thunks vs single-pass O(n) `builtins.mapAttrs`.",
		FixGuide:    "Replace with `builtins.mapAttrs (k: v: ...) s`.",
		BadExample:  `lib.genAttrs (builtins.attrNames cmds) (k: mkWrapper k cmds.${k})`,
		GoodExample: `builtins.mapAttrs (k: v: mkWrapper k v) cmds`,
	},
	{
		ID:          "PERF036",
		Name:        "any-eq-or-all-neq-over-elem",
		Title:       "`any (x: x == target)` / `all (x: x != target)` invokes Nix lambdas instead of native `builtins.elem`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "Testing membership with `builtins.any (x: x == target) xs` or non-membership with `builtins.all (x: x != target) xs` dispatches a Nix lambda on every element instead of running C++ `builtins.elem`.",
		Impact:      "45%–75% extra GC allocations and up to 40% slower CPU vs native C++ `builtins.elem`.",
		FixGuide:    "Replace with `builtins.elem target xs` or `!(builtins.elem target xs)`.",
		BadExample:  `builtins.any (x: x == target) items`,
		GoodExample: `builtins.elem target items`,
	},
	{
		ID:          "PERF037",
		Name:        "elem-any-all-of-map",
		Title:       "`elem`/`any`/`all` over `map` allocates an intermediate list instead of fusing into `builtins.any`/`builtins.all`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "Calling `elem target (map f xs)`, `any pred (map f xs)`, or `all pred (map f xs)` allocates an entire mapped list before scanning.",
		Impact:      "40%–87% extra allocations and up to 99% more thunks compared to fused short-circuiting `builtins.any`/`builtins.all`.",
		FixGuide:    "Fuse into `builtins.any (x: f x == target) xs`, `builtins.any (x: pred (f x)) xs`, or `builtins.all (x: pred (f x)) xs`.",
		BadExample:  `builtins.elem name (builtins.map (e: e.name) items)`,
		GoodExample: `builtins.any (e: e.name == name) items`,
	},
	{
		ID:          "PERF038",
		Name:        "chained-list-concat",
		Title:       "Long chained list concatenation (`++`) copies intermediate arrays repeatedly",
		Severity:    SeverityWarning,
		Category:    "complexity",
		AutoFixable: true,
		Summary:     "Chaining 6 or more `++` operators (`a ++ b ++ c ++ d ++ e ++ f ++ g`) allocates and copies intermediate list arrays in O(k^2 * m) instead of computing total length once.",
		Impact:      "45%–80% higher GC allocations compared to single-pass C++ `builtins.concatLists [ ... ]`.",
		FixGuide:    "Replace long `++` chains with `builtins.concatLists [ a b c ... ]`.",
		BadExample:  `a ++ b ++ c ++ d ++ e ++ f ++ g`,
		GoodExample: `builtins.concatLists [ a b c d e f g ]`,
	},
	{
		ID:          "PERF039",
		Name:        "subtract-or-intersect-lists-attr-names",
		Title:       "`subtractLists`/`intersectLists` with `attrNames s` scans linearly in O(n * m) instead of O(n log m) `hasAttr`",
		Severity:    SeverityWarning,
		Category:    "complexity",
		AutoFixable: true,
		Summary:     "`lib.subtractLists (attrNames s) xs` and `lib.intersectLists (attrNames s) xs` allocate a key list and run an O(m) linear `elem` scan for every element of `xs`.",
		Impact:      "O(n * m) comparisons and 50%–73% extra thunks vs O(n log m) `builtins.filter` + `builtins.hasAttr`.",
		FixGuide:    "Replace with `builtins.filter (x: !(builtins.isString x && builtins.hasAttr x s)) xs` (or without `!` for `intersectLists`).",
		BadExample:  `lib.subtractLists (builtins.attrNames allowed) items`,
		GoodExample: `builtins.filter (x: !(builtins.isString x && builtins.hasAttr x allowed)) items`,
	},
	{
		ID:          "PERF040",
		Name:        "map-of-range",
		Title:       "`map f (lib.range 0 (n - 1))` allocates an intermediate integer list instead of `builtins.genList`",
		Severity:    SeverityInfo,
		Category:    "memory",
		AutoFixable: true,
		Summary:     "`lib.range` itself allocates a list via `genList`, and wrapping it in `map` allocates a second list and extra thunks.",
		Impact:      "~35% extra GC allocations and 60%–86% more thunks vs single-pass C++ `builtins.genList`.",
		FixGuide:    "Replace `map f (lib.range 0 (n - 1))` with `builtins.genList f n` (or `builtins.genList (i: f (a + i)) (b - a + 1)` for `range a b`).",
		BadExample:  `builtins.map (i: "item-${toString i}") (lib.range 0 (n - 1))`,
		GoodExample: `builtins.genList (i: "item-${toString i}") n`,
	},
	{
		ID:          "PERF041",
		Name:        "head-of-reverse-list",
		Title:       "`head (reverseList xs)` allocates a full reversed copy just to get the last element",
		Severity:    SeverityWarning,
		Category:    "memory",
		AutoFixable: true,
		Summary:     "`builtins.head (lib.reverseList xs)` reverses the entire list in O(n) time and memory just to read its final element.",
		Impact:      "63%–92% extra GC allocations and 28%–58% more thunks vs O(1) `lib.last xs` / `builtins.elemAt xs (builtins.length xs - 1)`.",
		FixGuide:    "Replace with `lib.last xs` or `builtins.elemAt xs (builtins.length xs - 1)`.",
		BadExample:  `builtins.head (lib.reverseList parts)`,
		GoodExample: `builtins.elemAt parts (builtins.length parts - 1)`,
	},
	{
		ID:          "PERF042",
		Name:        "concat-strings-intersperse",
		Title:       "`concatStrings (intersperse sep xs)` allocates an interleaved list instead of `builtins.concatStringsSep`",
		Severity:    SeverityWarning,
		Category:    "memory",
		AutoFixable: true,
		Summary:     "`lib.intersperse sep xs` allocates a 2N-1 element list in pure Nix before `concatStrings` joins it.",
		Impact:      "65%–84% extra GC allocations and 70%–92% more thunks vs single-pass C++ `builtins.concatStringsSep`.",
		FixGuide:    "Replace with `builtins.concatStringsSep sep xs`.",
		BadExample:  `lib.concatStrings (lib.intersperse ", " items)`,
		GoodExample: `builtins.concatStringsSep ", " items`,
	},
	{
		ID:          "PERF043",
		Name:        "filter-of-filter",
		Title:       "Nested `filter p (filter q xs)` allocates an intermediate filtered list",
		Severity:    SeverityInfo,
		Category:    "memory",
		AutoFixable: true,
		Summary:     "Applying `builtins.filter` twice back-to-back allocates an intermediate list and runs two separate passes over the elements.",
		Impact:      "28%–38% extra GC allocations compared to a single fused `builtins.filter (x: q x && p x) xs` pass.",
		FixGuide:    "Fuse into a single `builtins.filter (x: q x && p x) xs` (keeping `q` before `p` to preserve short-circuit order).",
		BadExample:  `builtins.filter (x: x < 10) (builtins.filter (x: x > 0) xs)`,
		GoodExample: `builtins.filter (x: (x > 0) && (x < 10)) xs`,
	},
	{
		ID:          "PERF044",
		Name:        "root-list-files-recursive",
		Title:       "`lib.filesystem.listFilesRecursive` called on repository or parent root (`./.` or `../.`)",
		Severity:    SeverityWarning,
		Category:    "io",
		AutoFixable: false,
		Summary:     "Recursively traversing `./.` or `../.` during evaluation walks every subdirectory (including `.git`, `result`, `node_modules`, build artifacts) and invalidates eval cache on any file change.",
		Impact:      "Heavy filesystem stat/readDir overhead and frequent cache invalidation.",
		FixGuide:    "Scope `listFilesRecursive` to a dedicated subdirectory (e.g. `./modules`) or use `lib.fileset`.",
		BadExample:  `lib.filesystem.listFilesRecursive ./.`,
		GoodExample: `lib.filesystem.listFilesRecursive ./modules`,
	},
	{
		ID:          "PERF045",
		Name:        "static-attr-path-helper",
		Title:       "`attrByPath`/`hasAttrByPath`/`getAttrFromPath`/`setAttrByPath` with a static literal path",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "Passing a constant list of string literals to pure-Nix `lib.attrByPath`, `lib.hasAttrByPath`, `lib.getAttrFromPath`, or `lib.setAttrByPath` runs recursive Nix evaluation instead of native attribute syntax.",
		Impact:      "44%–98% extra GC allocations and 75%–99.9% more thunks vs native `.` / `or` / `?` / `{ a.b = v; }` AST evaluation.",
		FixGuide:    "Replace with native `s.a.b or default`, `s ? a.b`, `s.a.b`, or `{ a.b = value; }`.",
		BadExample:  `lib.attrByPath [ "services" "foo" "enable" ] false config`,
		GoodExample: `config.services.foo.enable or false`,
	},
	{
		ID:          "PERF046",
		Name:        "foldl-attrs-unused-key",
		Title:       "`lib.foldlAttrs` ignores the attribute key instead of folding `builtins.attrValues`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "`lib.foldlAttrs (acc: _: v: body) init s` allocates `attrNames s` and performs N `s.${name}` lookups in pure Nix even though the key is never used.",
		Impact:      "19%–84% extra GC allocations and 51%–91% more thunks vs native `builtins.foldl'` over `builtins.attrValues s`.",
		FixGuide:    "Replace with `builtins.foldl' (acc: v: body) init (builtins.attrValues s)`.",
		BadExample:  `lib.foldlAttrs (acc: _: v: acc + v) 0 attrs`,
		GoodExample: `builtins.foldl' (acc: v: acc + v) 0 (builtins.attrValues attrs)`,
	},
	{
		ID:          "PERF047",
		Name:        "concat-map-attrs-string-sep-unused-key",
		Title:       "`lib.concatMapAttrsStringSep` ignores the attribute key and allocates a throwaway attrset",
		Severity:    SeverityWarning,
		Category:    "memory",
		AutoFixable: true,
		Summary:     "`lib.concatMapAttrsStringSep sep (_: v: body) s` calls `mapAttrs` (allocating an intermediate attrset) before extracting values and joining strings.",
		Impact:      "12%–76% extra GC allocations and up to 85% more thunks vs `builtins.concatStringsSep` over `builtins.attrValues`.",
		FixGuide:    "Replace with `builtins.concatStringsSep sep (builtins.map (v: body) (builtins.attrValues s))`.",
		BadExample:  `lib.concatMapAttrsStringSep "\n" (_: v: v.line) entries`,
		GoodExample: `builtins.concatStringsSep "\n" (builtins.map (v: v.line) (builtins.attrValues entries))`,
	},
	{
		ID:          "PERF048",
		Name:        "concat-map-singleton-or-filter",
		Title:       "`concatMap` returning singleton/optional lists instead of `builtins.map` or `builtins.filter`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "`concatMap (x: [ expr ]) xs`, `concatMap (x: if cond then [ x ] else []) xs`, and `concatMap (x: lib.optional cond ...) xs` allocate N tiny temporary lists just to map or filter.",
		Impact:      "10%–96% extra GC allocations and 50%–99.9% more thunks vs direct `builtins.map` / `builtins.filter`.",
		FixGuide:    "Use `builtins.map` for singleton lists, `builtins.filter` for conditional identity lists, or `builtins.map` over `builtins.filter` for `lib.optional`.",
		BadExample:  `builtins.concatMap (x: lib.optional (x > 0) x) xs`,
		GoodExample: `builtins.filter (x: x > 0) xs`,
	},
	{
		ID:          "PERF049",
		Name:        "identity-concat-map-strings",
		Title:       "`concatMapStringsSep`/`concatMapStrings` with identity function instead of `builtins.concatStringsSep`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "`lib.concatMapStringsSep sep (x: x) xs` (or `lib.id`) allocates a redundant `map` list and invokes an identity closure per string.",
		Impact:      "30%–93% extra GC allocations and ~98% more thunks vs direct C++ `builtins.concatStringsSep`.",
		FixGuide:    "Replace with `builtins.concatStringsSep sep xs` (or `builtins.concatStringsSep \"\" xs`).",
		BadExample:  `lib.concatMapStringsSep "\n" (line: line) lines`,
		GoodExample: `builtins.concatStringsSep "\n" lines`,
	},
	{
		ID:          "PERF050",
		Name:        "intersect-or-subtract-lists-empty-check",
		Title:       "Testing `intersectLists`/`subtractLists` emptiness instead of short-circuiting `builtins.any`/`builtins.all`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "`lib.intersectLists a b == []` and `lib.subtractLists a b == []` compute the full O(n * m) result list without short-circuiting.",
		Impact:      "65%–93% extra GC allocations on early matches and ~94% more thunks vs short-circuiting `builtins.any`/`builtins.all`.",
		FixGuide:    "Use `!(builtins.any (x: builtins.elem x a) b)` for `intersectLists a b == []`, or `builtins.all (x: builtins.elem x a) b` for `subtractLists a b == []`.",
		BadExample:  `lib.intersectLists allowed requested != [ ]`,
		GoodExample: `builtins.any (x: builtins.elem x allowed) requested`,
	},
	{
		ID:          "PERF051",
		Name:        "count-zero-check",
		Title:       "Checking `lib.count pred xs == 0` / `> 0` instead of short-circuiting `builtins.any`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "`lib.count pred xs > 0` (or `== 0`, `!= 0`, `>= 1`) traverses and evaluates `pred` across the entire list via `foldl'` instead of stopping at the first match.",
		Impact:      "67%–97% extra GC allocations and ~95% more thunks vs short-circuiting `builtins.any`.",
		FixGuide:    "Replace with `builtins.any pred xs` or `!(builtins.any pred xs)`.",
		BadExample:  `lib.count (x: x.enable) items > 0`,
		GoodExample: `builtins.any (x: x.enable) items`,
	},
	{
		ID:          "PERF052",
		Name:        "reverse-list-of-sort",
		Title:       "`lib.reverseList (builtins.sort ...)` allocates an extra reversed copy instead of inverting the comparator",
		Severity:    SeverityWarning,
		Category:    "memory",
		AutoFixable: true,
		Summary:     "Sorting ascending and calling pure-Nix `lib.reverseList` allocates a full second list via `genList` + `elemAt`.",
		Impact:      "43%–95% extra GC allocations and 96%–99.9% more thunks vs sorting directly in descending order.",
		FixGuide:    "Invert the sort comparator directly (e.g., `builtins.sort (a: b: a > b) xs`). Note: if equal keys carry distinct payloads, check whether tie order matters.",
		BadExample:  `lib.reverseList (builtins.sort (a: b: a < b) versions)`,
		GoodExample: `builtins.sort (a: b: a > b) versions`,
	},
	{
		ID:          "PERF053",
		Name:        "fold-remove-attrs",
		Title:       "Folding `builtins.removeAttrs` one key at a time instead of a single bulk call",
		Severity:    SeverityError,
		Category:    "complexity",
		AutoFixable: true,
		Summary:     "`builtins.foldl' (acc: k: builtins.removeAttrs acc [ k ]) s keys` copies the entire attrset binding array on every removed key.",
		Impact:      "O(n * m) binding copies (~90% extra GC allocations at n=500) vs single-pass `builtins.removeAttrs s keys`.",
		FixGuide:    "Pass the entire key list directly to `builtins.removeAttrs s keys`.",
		BadExample:  `builtins.foldl' (acc: k: builtins.removeAttrs acc [ k ]) attrs dropKeys`,
		GoodExample: `builtins.removeAttrs attrs dropKeys`,
	},
	{
		ID:          "PERF054",
		Name:        "redundant-unique",
		Title:       "Redundant O(n^2) `lib.unique` on an already-unique list (`attrNames` or nested `unique`)",
		Severity:    SeverityWarning,
		Category:    "complexity",
		AutoFixable: true,
		Summary:     "`builtins.attrNames s` is guaranteed sorted and duplicate-free, and `lib.unique` is idempotent, yet `lib.unique` runs an O(n^2) `foldl'` + `elem` + `++` pass.",
		Impact:      "O(n^2) CPU and 63%–87% extra GC allocations for a no-op.",
		FixGuide:    "Remove the redundant `lib.unique` wrapper.",
		BadExample:  `lib.unique (builtins.attrNames cfg.datasets)`,
		GoodExample: `builtins.attrNames cfg.datasets`,
	},
	{
		ID:          "PERF055",
		Name:        "cubic-unique-in-fold",
		Title:       "O(n^2) `lib.unique` called inside a fold accumulator causes O(n^3) blowup",
		Severity:    SeverityError,
		Category:    "complexity",
		AutoFixable: true,
		Summary:     "Calling `lib.unique` inside `foldl'`/`foldl`/`foldr`/`foldlAttrs` re-deduplicates the growing accumulator on every iteration.",
		Impact:      "O(n^3) time and memory (~98% extra GC allocations, 48x memory blowup at n=200).",
		FixGuide:    "Collect all elements in O(n) with `builtins.concatLists`/`builtins.concatMap` and call `lib.unique` once outside the fold.",
		BadExample:  `builtins.foldl' (acc: x: lib.unique (acc ++ x)) [] lists`,
		GoodExample: `lib.unique (builtins.concatLists lists)`,
	},
	{
		ID:          "PERF056",
		Name:        "map-attrs-to-list-filter-attrs-unused-key",
		Title:       "`mapAttrsToList` over `filterAttrs` ignores keys and allocates two throwaway attrsets",
		Severity:    SeverityWarning,
		Category:    "memory",
		AutoFixable: true,
		Summary:     "`lib.mapAttrsToList (_: v: body) (lib.filterAttrs (_: v: pred) s)` builds a filtered attrset in pure Nix and then a mapped attrset before discarding both.",
		Impact:      "21%–83% extra GC allocations and 34%–85% more thunks vs `builtins.map` + `builtins.filter` over `builtins.attrValues`.",
		FixGuide:    "Replace with `builtins.map (v: body) (builtins.filter (v: pred) (builtins.attrValues s))`.",
		BadExample:  `lib.mapAttrsToList (_: v: v.pname) (lib.filterAttrs (_: v: v.enable) pkgs)`,
		GoodExample: `builtins.map (v: v.pname) (builtins.filter (v: v.enable) (builtins.attrValues pkgs))`,
	},
	{
		ID:          "PERF057",
		Name:        "list-to-attrs-name-value-pair",
		Title:       "`lib.nameValuePair` inside `listToAttrs (map ...)` or `lib.mapAttrs'` adds per-element closure overhead",
		Severity:    SeverityInfo,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "Calling curried pure-Nix `lib.nameValuePair k v` inside `listToAttrs (map ...)` or `lib.mapAttrs'` allocates extra function-application thunks per element vs an inline `{ name = k; value = v; }` literal.",
		Impact:      "12%–72% extra GC allocations and up to 85% more thunks vs inline `{ name = ...; value = ...; }` literals.",
		FixGuide:    "Use `{ name = k; value = v; }` directly inside `builtins.listToAttrs (builtins.map ...)` or `lib.mapAttrs'`.",
		BadExample:  `lib.mapAttrs' (k: v: lib.nameValuePair "x_${k}" v) attrs`,
		GoodExample: `lib.mapAttrs' (k: v: { name = "x_${k}"; value = v; }) attrs`,
	},
	{
		ID:          "PERF058",
		Name:        "map-attr-of-filter-has-attr",
		Title:       "`map (x: x.k) (filter (x: x ? k) xs)` runs two passes instead of native `builtins.catAttrs`",
		Severity:    SeverityInfo,
		Category:    "evaluation",
		AutoFixable: false,
		Summary:     "Filtering a list of attrsets for `x ? k` and mapping `x: x.k` allocates an intermediate filtered list and dispatches two lambdas per element.",
		Impact:      "Up to 21% extra GC allocations vs single-pass C++ `builtins.catAttrs \"k\" xs`.",
		FixGuide:    "When all elements of `xs` are guaranteed to be attrsets, replace with `builtins.catAttrs \"k\" xs` (note: `catAttrs` throws on non-attrset elements such as `null`).",
		BadExample:  `builtins.map (dep: dep.dev) (builtins.filter (dep: dep ? dev) inputs)`,
		GoodExample: `builtins.catAttrs "dev" inputs`,
	},
	{
		ID:          "PERF059",
		Name:        "head-of-tail-or-drop",
		Title:       "`head (tail xs)` / `head (drop n xs)` / `last (reverseList xs)` copies the list just to index one element",
		Severity:    SeverityWarning,
		Category:    "memory",
		AutoFixable: true,
		Summary:     "Slicing or reversing a list via `builtins.tail`, `lib.drop`, or `lib.reverseList` copies an O(n) pointer array just to read a single element at a known index.",
		Impact:      "40%–97% extra GC allocations and 33%–95% more thunks vs O(1) `builtins.elemAt` or `builtins.head`.",
		FixGuide:    "Replace `head (tail xs)` with `builtins.elemAt xs 1`, `head (drop n xs)` with `builtins.elemAt xs n`, or `last (reverseList xs)` with `builtins.head xs`.",
		BadExample:  `builtins.head (builtins.tail parts)`,
		GoodExample: `builtins.elemAt parts 1`,
	},
	{
		ID:          "PERF060",
		Name:        "filter-of-unique",
		Title:       "`filter pred (lib.unique xs)` runs O(n^2) deduplication before shrinking the list",
		Severity:    SeverityWarning,
		Category:    "complexity",
		AutoFixable: true,
		Summary:     "Applying O(n^2) `lib.unique` before O(n) `builtins.filter` forces quadratic deduplication over elements that `filter` immediately discards.",
		Impact:      "Up to 26%+ extra GC allocations (and quadratically worse on selective predicates) vs filtering first.",
		FixGuide:    "Swap the order to `lib.unique (builtins.filter pred xs)` so `unique` runs on the smaller filtered list.",
		BadExample:  `builtins.filter (x: x != "") (lib.unique profiles)`,
		GoodExample: `lib.unique (builtins.filter (x: x != "") profiles)`,
	},
	{
		ID:          "PERF061",
		Name:        "merge-attrs-list-small-literal",
		Title:       "`lib.mergeAttrsList` on a 1–3 element literal list adds pure-Nix divide-and-conquer overhead over `//`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "Calling pure-Nix `lib.mergeAttrsList` on a tiny static list `[ a b ]` or `[ a b c ]` invokes recursive binary-merge scaffolding instead of direct C++ `//`.",
		Impact:      "48%–89% extra GC allocations and 98%–99.9% more thunks vs native `a // b`.",
		FixGuide:    "Replace `lib.mergeAttrsList [ a b ]` with `a // b` (or `a // b // c` for 3 sets).",
		BadExample:  `lib.mergeAttrsList [ baseConfig extraConfig ]`,
		GoodExample: `baseConfig // extraConfig`,
	},
	{
		ID:          "PERF062",
		Name:        "imap-unused-index",
		Title:       "`lib.imap0` / `lib.imap1` ignores the index parameter instead of using `builtins.map`",
		Severity:    SeverityWarning,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "`lib.imap0 (_: v: body) xs` and `lib.imap1 (_: v: body) xs` run pure-Nix `genList` + `elemAt` with index thunks even though the index is never referenced.",
		Impact:      "40%–95% extra GC allocations and 95%–99.9% more thunks vs native `builtins.map`.",
		FixGuide:    "Replace with `builtins.map (v: body) xs`.",
		BadExample:  `lib.imap0 (_: item: item.name) items`,
		GoodExample: `builtins.map (item: item.name) items`,
	},
	{
		ID:          "PERF063",
		Name:        "any-elem-over-attr-names",
		Title:       "`any (k: elem k list) (attrNames s)` allocates keys and scans in O(n * m) instead of O(m log n) `hasAttr`",
		Severity:    SeverityWarning,
		Category:    "complexity",
		AutoFixable: true,
		Summary:     "Checking overlap between an attrset's keys and a list via `any (k: elem k list) (attrNames s)` allocates all attribute names and performs linear `elem` scans.",
		Impact:      "O(n * m) time and O(n) key-list allocation vs zero-allocation O(m log n) `builtins.any` + `builtins.hasAttr`.",
		FixGuide:    "Iterate `list` with `builtins.any (k: builtins.isString k && builtins.hasAttr k s) list`.",
		BadExample:  `builtins.any (k: builtins.elem k banned) (builtins.attrNames backends)`,
		GoodExample: `builtins.any (k: builtins.isString k && builtins.hasAttr k backends) banned`,
	},
	{
		ID:          "PERF064",
		Name:        "lib-remove-over-filter",
		Title:       "`lib.remove val xs` wraps `builtins.filter` in pure Nix",
		Severity:    SeverityInfo,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "`lib.remove val xs` is a curried pure-Nix wrapper around `builtins.filter (x: x != val) xs` that adds thunk and closure overhead on every call.",
		Impact:      "55%–94% extra GC allocations and 40%–83% more thunks on small/medium lists vs direct `builtins.filter`.",
		FixGuide:    "Replace with `builtins.filter (x: x != val) xs`.",
		BadExample:  `lib.remove "" pieces`,
		GoodExample: `builtins.filter (x: x != "") pieces`,
	},
	{
		ID:          "PERF065",
		Name:        "repeated-static-read-file",
		Title:       "Same static path read multiple times via `builtins.readFile` in one file",
		Severity:    SeverityWarning,
		Category:    "io",
		AutoFixable: false,
		Summary:     "Calling `builtins.readFile` repeatedly on the same constant path within a single file re-reads from disk and re-allocates the file contents each time.",
		Impact:      "Redundant filesystem I/O and duplicate string allocations.",
		FixGuide:    "Bind `builtins.readFile ./path` once in a `let` binding and reuse it.",
		BadExample:  `{ a = builtins.readFile ./ca.pem; b = builtins.readFile ./ca.pem; }`,
		GoodExample: `let ca = builtins.readFile ./ca.pem; in { a = ca; b = ca; }`,
	},
	{
		ID:          "PERF066",
		Name:        "lib-override-existing",
		Title:       "`lib.overrideExisting a b` runs pure-Nix `mapAttrs` lookup instead of `a // builtins.intersectAttrs a b`",
		Severity:    SeverityInfo,
		Category:    "evaluation",
		AutoFixable: true,
		Summary:     "`lib.overrideExisting a b` runs pure-Nix `mapAttrs (name: value: b.${name} or value) a` with a lookup thunk per key instead of C++ `builtins.intersectAttrs` + `//`.",
		Impact:      "Up to 54% extra GC allocations and 66% more thunks on small sets vs `a // builtins.intersectAttrs a b`.",
		FixGuide:    "Replace with `a // builtins.intersectAttrs a b` (bind `a` in a `let` if `a` is a non-trivial expression).",
		BadExample:  `lib.overrideExisting defaults overrides`,
		GoodExample: `defaults // builtins.intersectAttrs defaults overrides`,
	},
}

var catalogByID map[string]RuleMeta
var catalogByName map[string]RuleMeta

func init() {
	catalogByID = make(map[string]RuleMeta, len(catalog))
	catalogByName = make(map[string]RuleMeta, len(catalog))
	for i := range catalog {
		catalog[i].DocsURL = RuleDocURL(catalog[i].ID)
		r := catalog[i]
		catalogByID[r.ID] = r
		catalogByName[r.Name] = r
	}
}

// Catalog returns all registered lint rules in stable order.
func Catalog() []RuleMeta {
	out := make([]RuleMeta, len(catalog))
	copy(out, catalog)
	return out
}

// LookupRule finds a rule by ID (e.g. PERF001) or slug name (e.g. quadratic-list-concat).
func LookupRule(key string) (RuleMeta, bool) {
	k := strings.TrimSpace(key)
	if r, ok := catalogByID[strings.ToUpper(k)]; ok {
		return r, true
	}
	if r, ok := catalogByName[strings.ToLower(k)]; ok {
		return r, true
	}
	return RuleMeta{}, false
}
