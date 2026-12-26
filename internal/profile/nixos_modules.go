package profile

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ModulePhase summarizes evaluation cost attributed to a lib.evalModules phase.
type ModulePhase struct {
	Phase     string  `json:"phase"`      // module_discovery, option_decls, config_merge, type_checking, mkif_pushdown, fixed_point, package_eval
	Label     string  `json:"label"`      // human-readable label
	Samples   int64   `json:"samples"`    // sample count in this phase
	Pct       float64 `json:"pct"`        // share of total flamegraph samples
	ModulePct float64 `json:"module_pct"` // share of module-attributed samples
}

// ModuleCost summarizes evaluation cost attributed to a single NixOS / HM / nix-darwin / user module file.
type ModuleCost struct {
	Module   string  `json:"module"`              // normalized module path
	OrigFile string  `json:"orig_file,omitempty"` // original path if known
	Scope    string  `json:"scope"`               // user, store, expr
	Samples  int64   `json:"samples"`
	Pct      float64 `json:"pct"`                 // share of total flamegraph samples
	TopPhase string  `json:"top_phase,omitempty"` // dominant evalModules phase for this module
}

// OptionCost attributes NixOS / evalModules evaluation cost to a concrete option path
// (e.g. services.foo.bar, environment.systemPackages, systemd.services).
type OptionCost struct {
	OptionPath string  `json:"option_path"`
	Module     string  `json:"module,omitempty"`
	Samples    int64   `json:"samples"`
	Pct        float64 `json:"pct"`
	Snippet    string  `json:"snippet,omitempty"`
}

// NixOSModuleSummary holds auto-detected NixOS / Home Manager / nix-darwin / lib.evalModules attribution.
type NixOSModuleSummary struct {
	Detected           bool           `json:"detected"`
	DetectionReason    string         `json:"detection_reason,omitempty"`
	TotalModuleSamples int64          `json:"total_module_samples"`
	ModuleSharePct     float64        `json:"module_share_pct"`
	PhaseBreakdown     []ModulePhase  `json:"phase_breakdown,omitempty"`
	TopModules         []ModuleCost   `json:"top_modules,omitempty"`
	TopOptions         []OptionCost   `json:"top_options,omitempty"`
	MergeHotspots      []HotspotEntry `json:"merge_hotspots,omitempty"`
}

var modulePhaseLabels = map[string]string{
	"module_discovery": "Module Discovery & Imports",
	"option_decls":     "Option Declarations",
	"config_merge":     "Config Merging",
	"type_checking":    "Option Type Checking",
	"mkif_pushdown":    "mkIf / Property Pushdown",
	"fixed_point":      "Fixed-Point Resolution",
	"package_eval":     "Package / Derivation Eval",
}

var moduleSystemFuncs = []string{
	"evalModules",
	"mergeDefinitions",
	"mergeModules",
	"collectModules",
	"mergeOptionDecls",
	"pushDownProperties",
	"dischargeProperties",
	"evalOptionValue",
	"mergeEqualOption",
	"mergeOneOption",
	"unifyModuleSyntax",
	"applyModuleArgsIfFunction",
}

var installableModuleTokens = []string{
	"nixosConfigurations.",
	"homeConfigurations.",
	"darwinConfigurations.",
	"nixosModules.",
	"homeManagerModules.",
	"darwinModules.",
}

// DetectNixOSModules automatically detects NixOS / Home Manager / nix-darwin / lib.evalModules
// evaluations from the ProfileResult command and flamegraph, returning nil if not detected.
func DetectNixOSModules(r *ProfileResult, topN int) *NixOSModuleSummary {
	if r == nil {
		return nil
	}
	if topN <= 0 {
		topN = 15
	}

	var reasons []string
	seenReasons := make(map[string]bool)
	addReason := func(msg string) {
		if !seenReasons[msg] {
			seenReasons[msg] = true
			reasons = append(reasons, msg)
		}
	}

	// 1. Check command / installable hints.
	cmdHasModuleTarget := false
	for _, arg := range r.Command {
		for _, tok := range installableModuleTokens {
			if strings.Contains(arg, tok) {
				cmdHasModuleTarget = true
				addReason("installable matches " + tok)
			}
		}
		if strings.Contains(arg, "evalModules") {
			addReason("command references evalModules")
		}
	}

	// 2. Inspect flamegraph frames for lib/modules.nix, module-system functions, or module paths.
	fg := r.Flamegraph
	matchedFuncs := make(map[string]bool)
	hasModulesNix := false
	hasModuleTree := false

	checkFrameStr := func(frame string) {
		file, name := splitDisplayFrame(frame)
		if isModulesNixFile(file) {
			hasModulesNix = true
		}
		if isSystemModuleTreePath(file) {
			hasModuleTree = true
		}
		for _, fn := range moduleSystemFuncs {
			if frameMatchesFunc(name, frame, fn) {
				matchedFuncs[fn] = true
			}
		}
	}

	if fg != nil {
		for _, st := range fg.FoldedStacks {
			for _, fr := range st.Frames {
				checkFrameStr(fr)
			}
		}
		for _, h := range fg.TopInclusive {
			checkFrameStr(h.Display)
		}
		for _, h := range fg.TopSelf {
			checkFrameStr(h.Display)
		}
		for _, f := range fg.TopFiles {
			if isModulesNixFile(f.NormFile) {
				hasModulesNix = true
			}
			if isSystemModuleTreePath(f.NormFile) {
				hasModuleTree = true
			}
		}
	}

	if hasModulesNix {
		addReason("flamegraph references lib/modules.nix")
	}
	if hasModuleTree {
		addReason("flamegraph references NixOS/Home-Manager/nix-darwin module paths")
	}
	if len(matchedFuncs) > 0 {
		fns := make([]string, 0, len(matchedFuncs))
		for fn := range matchedFuncs {
			fns = append(fns, fn)
		}
		sort.Strings(fns)
		if len(fns) > 4 {
			fns = fns[:4]
		}
		addReason("evalModules frames: " + strings.Join(fns, ", "))
	}

	if len(reasons) == 0 {
		return nil
	}

	summary := &NixOSModuleSummary{
		Detected:        true,
		DetectionReason: strings.Join(reasons, "; "),
	}

	if fg == nil || fg.TotalSamples <= 0 {
		// Even without flamegraph samples, Derived.TopAttributes may reveal option paths.
		if len(r.Derived.TopAttributes) > 0 {
			summary.TopOptions = extractTopNixOSOptions(r, nil, nil, nil, 0, topN)
		}
		return summary
	}

	// Build stacks list from FoldedStacks, or fall back to TopCallPaths / TopInclusive.
	stacks := fg.FoldedStacks
	if len(stacks) == 0 && len(fg.TopCallPaths) > 0 {
		stacks = make([]FoldedStackEntry, 0, len(fg.TopCallPaths))
		for _, cp := range fg.TopCallPaths {
			rawParts := strings.Split(cp.Path, " -> ")
			var frs []string
			for _, p := range rawParts {
				p = strings.TrimSpace(strings.Split(p, " [x")[0])
				if p == "" || strings.HasPrefix(p, "...") {
					continue
				}
				frs = append(frs, p)
			}
			if len(frs) > 0 && cp.Samples > 0 {
				stacks = append(stacks, FoldedStackEntry{Frames: frs, Samples: cp.Samples})
			}
		}
	}
	if len(stacks) == 0 && len(fg.TopInclusive) > 0 {
		stacks = make([]FoldedStackEntry, 0, len(fg.TopInclusive))
		for _, h := range fg.TopInclusive {
			if h.InclSamples > 0 {
				stacks = append(stacks, FoldedStackEntry{Frames: []string{h.Display}, Samples: h.InclSamples})
			}
		}
	}

	// Index original paths from TopFiles / TopInclusive for richer OrigFile metadata.
	origFileByNorm := make(map[string]string)
	scopeByNorm := make(map[string]string)
	for _, f := range fg.TopFiles {
		if f.OrigFile != "" {
			origFileByNorm[f.NormFile] = f.OrigFile
		}
		if f.Scope != "" {
			scopeByNorm[f.NormFile] = f.Scope
		}
	}
	for _, h := range fg.TopInclusive {
		if h.NormFile != "" {
			if h.File != "" {
				origFileByNorm[h.NormFile] = h.File
			}
			if h.Scope != "" {
				scopeByNorm[h.NormFile] = h.Scope
			}
		}
	}
	for _, h := range fg.TopSelf {
		if h.NormFile != "" {
			if h.File != "" && origFileByNorm[h.NormFile] == "" {
				origFileByNorm[h.NormFile] = h.File
			}
			if h.Scope != "" && scopeByNorm[h.NormFile] == "" {
				scopeByNorm[h.NormFile] = h.Scope
			}
		}
	}
	for _, h := range fg.UserHotspots {
		if h.NormFile != "" {
			if h.File != "" && origFileByNorm[h.NormFile] == "" {
				origFileByNorm[h.NormFile] = h.File
			}
			if h.Scope != "" && scopeByNorm[h.NormFile] == "" {
				scopeByNorm[h.NormFile] = h.Scope
			}
		}
	}

	phaseSamples := make(map[string]int64)
	type modAgg struct {
		module  string
		scope   string
		samples int64
		byPhase map[string]int64
	}
	modMap := make(map[string]*modAgg)
	type mergeAgg struct {
		display string
		file    string
		line    int
		col     int
		name    string
		scope   string
		self    int64
		incl    int64
	}
	mergeMap := make(map[string]*mergeAgg)

	var totalModSamples int64

	for _, st := range stacks {
		if st.Samples <= 0 || len(st.Frames) == 0 {
			continue
		}
		isModStack := cmdHasModuleTarget || stackInvolvesModuleSystem(st.Frames)
		if !isModStack {
			continue
		}
		totalModSamples += st.Samples

		phase := classifyEvalModulesPhase(st.Frames)
		phaseSamples[phase] += st.Samples

		if modFile, modScope := findDeepestModuleFile(st.Frames, scopeByNorm); modFile != "" {
			ag, ok := modMap[modFile]
			if !ok {
				ag = &modAgg{
					module:  modFile,
					scope:   modScope,
					byPhase: make(map[string]int64),
				}
				modMap[modFile] = ag
			}
			ag.samples += st.Samples
			ag.byPhase[phase] += st.Samples
		}

		// Accumulate merge / module-system frame hotspots from the stack.
		seenMerge := make(map[string]bool)
		for idx, fr := range st.Frames {
			if !isMergeOrModuleHotspotFrame(fr) {
				continue
			}
			ag, ok := mergeMap[fr]
			if !ok {
				nf, ln, col, fn := parseDisplayParts(fr)
				sc := scopeByNorm[nf]
				if sc == "" {
					sc = inferFrameScope(fr)
				}
				ag = &mergeAgg{
					display: fr,
					file:    nf,
					line:    ln,
					col:     col,
					name:    fn,
					scope:   sc,
				}
				mergeMap[fr] = ag
			}
			if !seenMerge[fr] {
				seenMerge[fr] = true
				ag.incl += st.Samples
			}
			if idx == len(st.Frames)-1 {
				ag.self += st.Samples
			}
		}
	}

	totalF := float64(fg.TotalSamples)
	summary.TotalModuleSamples = totalModSamples
	summary.ModuleSharePct = 100.0 * float64(totalModSamples) / totalF

	// Phase breakdown sorted by samples descending.
	if totalModSamples > 0 {
		modF := float64(totalModSamples)
		phases := make([]ModulePhase, 0, len(phaseSamples))
		for p, cnt := range phaseSamples {
			label := modulePhaseLabels[p]
			if label == "" {
				label = p
			}
			phases = append(phases, ModulePhase{
				Phase:     p,
				Label:     label,
				Samples:   cnt,
				Pct:       100.0 * float64(cnt) / totalF,
				ModulePct: 100.0 * float64(cnt) / modF,
			})
		}
		sort.Slice(phases, func(i, j int) bool {
			if phases[i].Samples != phases[j].Samples {
				return phases[i].Samples > phases[j].Samples
			}
			return phases[i].Phase < phases[j].Phase
		})
		summary.PhaseBreakdown = phases
	}

	// Top modules sorted by samples descending.
	if len(modMap) > 0 {
		mods := make([]ModuleCost, 0, len(modMap))
		for _, ag := range modMap {
			topPhase := ""
			var topPhaseCnt int64
			for p, c := range ag.byPhase {
				if c > topPhaseCnt || (c == topPhaseCnt && p < topPhase) {
					topPhase = p
					topPhaseCnt = c
				}
			}
			mods = append(mods, ModuleCost{
				Module:   ag.module,
				OrigFile: origFileByNorm[ag.module],
				Scope:    ag.scope,
				Samples:  ag.samples,
				Pct:      100.0 * float64(ag.samples) / totalF,
				TopPhase: topPhase,
			})
		}
		sort.Slice(mods, func(i, j int) bool {
			if mods[i].Samples != mods[j].Samples {
				return mods[i].Samples > mods[j].Samples
			}
			return mods[i].Module < mods[j].Module
		})
		if len(mods) > topN {
			mods = mods[:topN]
		}
		summary.TopModules = mods
	}

	// Merge hotspots sorted by inclusive samples descending.
	if len(mergeMap) > 0 {
		hs := make([]HotspotEntry, 0, len(mergeMap))
		for _, ag := range mergeMap {
			orig := origFileByNorm[ag.file]
			hs = append(hs, HotspotEntry{
				Display:     ag.display,
				File:        orig,
				NormFile:    ag.file,
				Line:        ag.line,
				Col:         ag.col,
				Name:        ag.name,
				Scope:       ag.scope,
				SelfSamples: ag.self,
				SelfPct:     100.0 * float64(ag.self) / totalF,
				InclSamples: ag.incl,
				InclPct:     100.0 * float64(ag.incl) / totalF,
			})
		}
		sort.Slice(hs, func(i, j int) bool {
			if hs[i].InclSamples != hs[j].InclSamples {
				return hs[i].InclSamples > hs[j].InclSamples
			}
			if hs[i].SelfSamples != hs[j].SelfSamples {
				return hs[i].SelfSamples > hs[j].SelfSamples
			}
			return hs[i].Display < hs[j].Display
		})
		if len(hs) > min(10, topN) {
			hs = hs[:min(10, topN)]
		}
		attachSnippets(hs)
		summary.MergeHotspots = hs
	}

	summary.TopOptions = extractTopNixOSOptions(r, stacks, origFileByNorm, scopeByNorm, totalModSamples, topN)

	return summary
}

func stackInvolvesModuleSystem(frames []string) bool {
	for _, fr := range frames {
		file, name := splitDisplayFrame(fr)
		if isModulesNixFile(file) || isTypesNixFile(file) || isOptionsNixFile(file) || isSystemModuleTreePath(file) {
			return true
		}
		for _, fn := range moduleSystemFuncs {
			if frameMatchesFunc(name, fr, fn) {
				return true
			}
		}
	}
	return false
}

// classifyEvalModulesPhase walks a stack from leaf to root to determine the most specific
// lib.evalModules evaluation phase responsible for this sample.
func classifyEvalModulesPhase(frames []string) string {
	// Pass 1 (leaf -> root): specific high-signal phases.
	for i := len(frames) - 1; i >= 0; i-- {
		file, name := splitDisplayFrame(frames[i])
		lowName := strings.ToLower(name)
		lowFile := strings.ToLower(file)

		// mkif_pushdown
		if strings.Contains(lowName, "pushdownproperties") ||
			strings.Contains(lowName, "dischargeproperties") ||
			strings.Contains(lowName, "filteroverrides") ||
			strings.Contains(lowName, "sortproperties") ||
			strings.Contains(lowName, "mergeproperties") ||
			name == "mkIf" || name == "mkMerge" || name == "mkOverride" ||
			name == "mkDefault" || name == "mkForce" || name == "mkOrder" ||
			name == "mkBefore" || name == "mkAfter" || name == "mkOptionDefault" {
			return "mkif_pushdown"
		}

		// type_checking
		if isTypesNixFile(file) ||
			strings.Contains(lowName, "mergeequaloption") ||
			strings.Contains(lowName, "mergeoneoption") ||
			strings.Contains(lowName, "optiontype") ||
			strings.Contains(lowName, "checkmerge") ||
			(isModulesNixFile(file) && (strings.Contains(lowName, "check") || strings.Contains(lowName, "type"))) {
			return "type_checking"
		}

		// option_decls
		if isOptionsNixFile(file) ||
			strings.Contains(lowName, "mergeoptiondecls") ||
			strings.Contains(lowName, "mkoption") ||
			strings.Contains(lowName, "mkenableoption") ||
			strings.Contains(lowName, "mkpackageoption") ||
			strings.Contains(lowName, "mksinkundeclaredoptions") ||
			strings.Contains(lowName, "mkremovedoptionmodule") ||
			strings.Contains(lowName, "mkrenamedoptionmodule") ||
			strings.Contains(lowName, "showoption") {
			return "option_decls"
		}

		// package_eval
		if strings.Contains(lowFile, "/pkgs/") ||
			strings.HasPrefix(lowFile, "pkgs/") ||
			strings.Contains(lowFile, "make-derivation.nix") ||
			strings.Contains(lowFile, "all-packages.nix") ||
			strings.Contains(lowName, "mkderivation") ||
			strings.Contains(lowName, "callpackage") ||
			strings.Contains(lowName, "derivationstrict") {
			return "package_eval"
		}

		// fixed_point
		if strings.HasSuffix(lowFile, "/fixed-points.nix") ||
			lowFile == "fixed-points.nix" ||
			name == "fix" || name == "fix'" || name == "extends" ||
			name == "composeExtensions" || name == "makeExtensible" ||
			strings.Contains(lowName, "extendmodules") {
			return "fixed_point"
		}

		// module_discovery
		if strings.Contains(lowName, "collectmodules") ||
			strings.Contains(lowName, "unifymodulesyntax") ||
			strings.Contains(lowName, "applymoduleargs") ||
			strings.Contains(lowName, "loadmodule") ||
			strings.Contains(lowName, "importapply") ||
			strings.Contains(lowName, "disabledmodules") {
			return "module_discovery"
		}

		// config_merge
		if strings.Contains(lowName, "mergedefinitions") ||
			strings.Contains(lowName, "mergemodules") ||
			strings.Contains(lowName, "evaloptionvalue") ||
			strings.Contains(lowName, "mergedefaultoption") ||
			strings.Contains(lowName, "highestprio") ||
			(isModulesNixFile(file) && (strings.Contains(lowName, "zipattrswith") || strings.Contains(lowName, "merge"))) {
			return "config_merge"
		}
	}

	// Pass 2 (leaf -> root): broader fallback for anonymous lambdas inside lib/modules.nix or evalModules.
	for i := len(frames) - 1; i >= 0; i-- {
		file, name := splitDisplayFrame(frames[i])
		if isModulesNixFile(file) {
			if strings.Contains(strings.ToLower(name), "evalmodules") || strings.Contains(strings.ToLower(name), "withwarnings") {
				return "module_discovery"
			}
			return "config_merge"
		}
		if strings.Contains(name, "evalModules") {
			return "module_discovery"
		}
	}

	return "config_merge"
}

// findDeepestModuleFile walks a stack from leaf to root to find the deepest
// NixOS, Home Manager, nix-darwin, or user module file responsible for the stack.
func findDeepestModuleFile(frames []string, scopeByNorm map[string]string) (string, string) {
	// Pass 1: prefer concrete module files (NixOS/HM/darwin modules or user .nix files outside core lib/).
	for i := len(frames) - 1; i >= 0; i-- {
		file, _ := splitDisplayFrame(frames[i])
		if file == "" || file == "<expr>" || strings.HasPrefix(file, "primop") || strings.HasPrefix(file, "<root>") || isRuntimePseudoPath(file) {
			continue
		}
		if isCoreNixpkgsLibFile(file) {
			continue
		}
		sc := scopeByNorm[file]
		if sc == "" {
			sc = inferFrameScope(frames[i])
		}
		if sc == "runtime" || sc == "internal" {
			continue
		}
		if isSystemModuleTreePath(file) || sc == "user" || strings.Contains(file, "/modules/") {
			return file, sc
		}
	}

	// Pass 2: if evaluation used inline modules (`--expr 'lib.evalModules { modules = [ ... ]; }'`),
	// attribute to `<expr>` so inline module profiles still show attribution.
	for i := len(frames) - 1; i >= 0; i-- {
		file, _ := splitDisplayFrame(frames[i])
		if file == "<expr>" {
			return "<expr>", "expr"
		}
	}
	return "", ""
}

func isModulesNixFile(file string) bool {
	return file == "lib/modules.nix" || strings.HasSuffix(file, "/lib/modules.nix") || strings.HasSuffix(file, "/modules.nix") && strings.Contains(file, "/lib/")
}

func isTypesNixFile(file string) bool {
	return file == "lib/types.nix" || strings.HasSuffix(file, "/lib/types.nix")
}

func isOptionsNixFile(file string) bool {
	return file == "lib/options.nix" || strings.HasSuffix(file, "/lib/options.nix")
}

func isSystemModuleTreePath(file string) bool {
	return strings.Contains(file, "/nixos/modules/") ||
		strings.Contains(file, "/home-manager/modules/") ||
		strings.Contains(file, "/nix-darwin/modules/") ||
		strings.HasPrefix(file, "nixos/modules/") ||
		strings.HasPrefix(file, "home-manager/modules/") ||
		strings.HasPrefix(file, "nix-darwin/modules/")
}

func isCoreNixpkgsLibFile(file string) bool {
	if isModulesNixFile(file) || isTypesNixFile(file) || isOptionsNixFile(file) {
		return true
	}
	// Exclude nixpkgs/lib/* helper files (lists.nix, attrsets.nix, trivial.nix, strings.nix, etc.)
	// while still allowing user modules like `my-project/modules/foo.nix` or `nixos/modules/...`.
	if isSystemModuleTreePath(file) {
		return false
	}
	low := strings.ToLower(file)
	if strings.Contains(low, "nixpkgs/lib/") ||
		strings.Contains(low, "<nixpkgs>/lib/") ||
		strings.Contains(low, "<source>/lib/") ||
		(strings.Contains(low, "nixpkgs") && strings.Contains(low, "»/lib/")) ||
		strings.HasPrefix(low, "lib/") {
		// Check if it's a known nixpkgs lib helper file rather than a user module directory.
		for _, helper := range []string{
			"/lib/modules.nix", "/lib/types.nix", "/lib/options.nix", "/lib/lists.nix",
			"/lib/attrsets.nix", "/lib/strings.nix", "/lib/trivial.nix", "/lib/fixed-points.nix",
			"/lib/default.nix", "/lib/debug.nix", "/lib/customisation.nix", "/lib/asserts.nix",
			"/lib/meta.nix", "/lib/path/", "/lib/fileset/", "/lib/sources.nix",
		} {
			if strings.Contains(low, helper) || strings.HasPrefix(low, strings.TrimPrefix(helper, "/")) {
				return true
			}
		}
	}
	return false
}

func isMergeOrModuleHotspotFrame(frame string) bool {
	file, name := splitDisplayFrame(frame)
	if isModulesNixFile(file) || isTypesNixFile(file) || isOptionsNixFile(file) {
		return true
	}
	for _, fn := range moduleSystemFuncs {
		if frameMatchesFunc(name, frame, fn) {
			return true
		}
	}
	return false
}

func frameMatchesFunc(name, fullFrame, fn string) bool {
	if name == fn || strings.HasSuffix(name, "."+fn) {
		return true
	}
	return strings.HasSuffix(fullFrame, ":"+fn)
}

func splitDisplayFrame(display string) (file, name string) {
	f, _, _, n := parseDisplayParts(display)
	return f, n
}

func parseDisplayParts(display string) (file string, line int, col int, name string) {
	if display == "" || strings.HasPrefix(display, "primop:") || !strings.Contains(display, ":") {
		return "", 0, 0, display
	}
	parts := strings.Split(display, ":")
	if len(parts) >= 4 {
		if ln, err1 := strconv.Atoi(parts[len(parts)-3]); err1 == nil {
			if c, err2 := strconv.Atoi(parts[len(parts)-2]); err2 == nil {
				return strings.Join(parts[:len(parts)-3], ":"), ln, c, parts[len(parts)-1]
			}
		}
	}
	if len(parts) >= 3 {
		if ln, err1 := strconv.Atoi(parts[len(parts)-2]); err1 == nil {
			if c, err2 := strconv.Atoi(parts[len(parts)-1]); err2 == nil {
				return strings.Join(parts[:len(parts)-2], ":"), ln, c, ""
			}
		}
	}
	if isRuntimePseudoPath(display) {
		return "", 0, 0, display
	}
	return display, 0, 0, ""
}

// PhaseDisplayName returns the human-readable label for a module phase slug.
func PhaseDisplayName(phase string) string {
	if lbl, ok := modulePhaseLabels[phase]; ok {
		return lbl
	}
	if phase == "" {
		return "unknown"
	}
	return fmt.Sprintf("%s", phase)
}

var (
	// Matches `config.<path>` or `options.<path>` anywhere in a line or snippet.
	reConfigOrOptionsPath = regexp.MustCompile(`\b(config|options)\.([A-Za-z_][A-Za-z0-9_-]*(?:\.[A-Za-z_][A-Za-z0-9_-]*)*)`)
	// Matches `cfg = config.<path>;` alias declarations common in NixOS modules.
	reCfgAliasDecl = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_-]*)\s*=\s*config\.([A-Za-z_][A-Za-z0-9_-]*(?:\.[A-Za-z_][A-Za-z0-9_-]*)*)\s*;`)
	// Matches an attribute assignment LHS at the start of a trimmed Nix line:
	//   services.foo.bar = ...
	//   options.myApp.enable = lib.mkOption { ...
	//   virtualHosts."example.com" = {
	reNixAttrAssignLHS = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*(?:\.(?:[A-Za-z_][A-Za-z0-9_-]*|"[^"]+"))*)\s*=([^=]|$)`)
	// Matches known top-level NixOS / Home Manager / nix-darwin option paths in snippets.
	reKnownOptionPath = regexp.MustCompile(`\b((?:services|systemd|environment|networking|boot|programs|security|users|hardware|virtualisation|nix|nixpkgs|system|fileSystems|swapDevices|console|i18n|time|fonts|sound|powerManagement|documentation|xdg|home|wayland|xserver|qt|gtk|targets|launchd|homebrew)\.[A-Za-z_][A-Za-z0-9_-]*(?:\.[A-Za-z_][A-Za-z0-9_-]*)*)`)
	// Matches Nix error-context frames such as `while evaluating the option 'services.openssh.enable':`
	// or `primop addErrorContext:while evaluating the option `systemd.services.foo':`.
	reEvalOptionCtx = regexp.MustCompile(`while evaluating the option [` + "`'\"" + `]([^` + "`'\"" + `]+)[` + "`'\"" + `]`)
	// Fallback match for addErrorContext frames mentioning `option '<dotted.path>'`.
	reAddErrCtxOption = regexp.MustCompile(`addErrorContext.*\boption\s+[` + "`'\"" + `]([A-Za-z_][A-Za-z0-9_"-]*\.[A-Za-z0-9_."-]+)[` + "`'\"" + `]`)
)

// noisyBareOptionNames are generic single-word submodule/attrset field names that should
// never be reported as top-level NixOS options unless qualified with a dotted prefix.
var noisyBareOptionNames = map[string]bool{
	"type":        true,
	"gid":         true,
	"uid":         true,
	"text":        true,
	"user":        true,
	"group":       true,
	"name":        true,
	"value":       true,
	"enable":      true,
	"package":     true,
	"source":      true,
	"target":      true,
	"mode":        true,
	"default":     true,
	"description": true,
	"example":     true,
	"script":      true,
	"command":     true,
	"settings":    true,
	"extraConfig": true,
	"path":        true,
	"args":        true,
	"deps":        true,
	"data":        true,
}

var knownOptionNamespaces = map[string]bool{
	"services":        true,
	"systemd":         true,
	"environment":     true,
	"networking":      true,
	"boot":            true,
	"programs":        true,
	"security":        true,
	"users":           true,
	"hardware":        true,
	"virtualisation":  true,
	"nix":             true,
	"nixpkgs":         true,
	"system":          true,
	"fileSystems":     true,
	"swapDevices":     true,
	"console":         true,
	"i18n":            true,
	"time":            true,
	"fonts":           true,
	"sound":           true,
	"powerManagement": true,
	"documentation":   true,
	"xdg":             true,
	"home":            true,
	"wayland":         true,
	"xserver":         true,
	"qt":              true,
	"gtk":             true,
	"targets":         true,
	"launchd":         true,
	"homebrew":        true,
}

var mkOptionMetaAttrs = map[string]bool{
	"type":        true,
	"default":     true,
	"defaultText": true,
	"example":     true,
	"description": true,
	"apply":       true,
	"internal":    true,
	"visible":     true,
	"readOnly":    true,
}

var ignoredOptionLeadingTokens = map[string]bool{
	"lib":      true,
	"pkgs":     true,
	"builtins": true,
	"self":     true,
	"inputs":   true,
	"super":    true,
	"final":    true,
	"prev":     true,
	"imports":  true,
	"meta":     true,
	"let":      true,
	"in":       true,
	"with":     true,
	"inherit":  true,
	"assert":   true,
	"if":       true,
	"then":     true,
	"else":     true,
}

// extractTopNixOSOptions extracts and ranks concrete NixOS / evalModules option paths
// contributing to mergeDefinitions and module evaluation cost.
func extractTopNixOSOptions(
	r *ProfileResult,
	stacks []FoldedStackEntry,
	origFileByNorm map[string]string,
	scopeByNorm map[string]string,
	totalModSamples int64,
	topN int,
) []OptionCost {
	if r == nil {
		return nil
	}
	if topN <= 0 {
		topN = 15
	}

	// Build snippet and original-file caches from available flamegraph/stats metadata.
	snippetByDisplay := make(map[string]string)
	origFiles := make(map[string]string, len(origFileByNorm))
	for k, v := range origFileByNorm {
		origFiles[k] = v
	}
	if r.Flamegraph != nil {
		for _, list := range [][]HotspotEntry{
			r.Flamegraph.TopInclusive,
			r.Flamegraph.TopSelf,
			r.Flamegraph.UserHotspots,
		} {
			for _, h := range list {
				if h.Snippet != "" && snippetByDisplay[h.Display] == "" {
					snippetByDisplay[h.Display] = h.Snippet
				}
				if h.NormFile != "" && h.File != "" && origFiles[h.NormFile] == "" {
					origFiles[h.NormFile] = h.File
				}
			}
		}
	}
	// Also index full paths from NixStats.Attributes for Derived.TopAttributes resolution.
	attrOrigByDisplay := make(map[string]string)
	if r.NixStats != nil {
		for _, at := range r.NixStats.Attributes {
			nf, _ := normalizeFilePath(at.File, r.WorkDir)
			disp := fmt.Sprintf("%s:%d:%d", nf, at.Line, at.Column)
			if at.File != "" {
				attrOrigByDisplay[disp] = at.File
				if origFiles[nf] == "" {
					origFiles[nf] = at.File
				}
			}
		}
	}

	resolveDiskPath := func(normFile string) string {
		if normFile == "" || normFile == "<expr>" || strings.HasPrefix(normFile, "primop") || isRuntimePseudoPath(normFile) {
			return ""
		}
		if strings.HasPrefix(normFile, "«path:") {
			if end := strings.Index(normFile, "»/"); end > 0 {
				localRoot := normFile[len("«path:"):end]
				subPath := normFile[end+len("»/"):]
				return filepath.Join(localRoot, subPath)
			}
			return ""
		}
		if strings.HasPrefix(normFile, "«") {
			return ""
		}
		if orig := origFiles[normFile]; orig != "" {
			return orig
		}
		if filepath.IsAbs(normFile) {
			return normFile
		}
		if !strings.HasPrefix(normFile, "<") && r.WorkDir != "" {
			return filepath.Join(r.WorkDir, normFile)
		}
		return ""
	}

	fileCache := make(map[string][]string)
	cfgAliasCache := make(map[string]map[string]string)
	loadFileLines := func(path string) []string {
		if path == "" || strings.HasPrefix(path, "«") {
			return nil
		}
		if lines, ok := fileCache[path]; ok {
			return lines
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			fileCache[path] = nil
			return nil
		}
		lines := strings.Split(string(raw), "\n")
		fileCache[path] = lines
		return lines
	}
	loadCfgAliases := func(path string, lines []string) map[string]string {
		if m, ok := cfgAliasCache[path]; ok {
			return m
		}
		m := extractCfgAliases(lines)
		cfgAliasCache[path] = m
		return m
	}

	type optAgg struct {
		optionPath string
		samples    int64
		modHits    map[string]int64
		snippet    string
		fromStack  bool
	}
	optMap := make(map[string]*optAgg)
	recordOption := func(optPath, modFile, snippet string, samples int64, fromStack bool) {
		optPath = normalizeOptionPath(optPath)
		if optPath == "" || samples <= 0 {
			return
		}
		ag, ok := optMap[optPath]
		if !ok {
			ag = &optAgg{
				optionPath: optPath,
				modHits:    make(map[string]int64),
			}
			optMap[optPath] = ag
		}
		if fromStack {
			ag.samples += samples
			ag.fromStack = true
		} else if !ag.fromStack {
			ag.samples += samples
		}
		if modFile != "" {
			ag.modHits[modFile] += samples
		}
		if ag.snippet == "" && snippet != "" {
			ag.snippet = trimOptionSnippet(snippet)
		}
	}

	// 1. Walk module-system folded stacks and extract concrete option paths from module frames.
	cmdHasModuleTarget := false
	for _, arg := range r.Command {
		for _, tok := range installableModuleTokens {
			if strings.Contains(arg, tok) {
				cmdHasModuleTarget = true
				break
			}
		}
	}

	var mergeStackSamples int64
	for _, st := range stacks {
		if st.Samples <= 0 || len(st.Frames) == 0 {
			continue
		}
		if !cmdHasModuleTarget && !stackInvolvesModuleSystem(st.Frames) {
			continue
		}
		if stackInvolvesMerge(st.Frames) {
			mergeStackSamples += st.Samples
		}

		// Scan from leaf to root for the deepest frame yielding an option path.
		var foundOpt, foundMod, foundSnip string
		for i := len(st.Frames) - 1; i >= 0; i-- {
			fr := st.Frames[i]
			// Check addErrorContext / `while evaluating the option '...'` even on lib/modules.nix frames!
			if opt := extractOptionPathFromErrorContext(fr); opt != "" {
				foundOpt = opt
				foundSnip = snippetByDisplay[fr]
				break
			}
			nf, ln, _, fnName := parseDisplayParts(fr)
			if nf != "" && isCoreNixpkgsLibFile(nf) {
				continue
			}

			// First try reading the source file at (nf, ln) for enclosing option context.
			diskPath := resolveDiskPath(nf)
			if diskPath != "" && ln > 0 {
				if lines := loadFileLines(diskPath); len(lines) > 0 && ln <= len(lines) {
					aliases := loadCfgAliases(diskPath, lines)
					if opt, snip := extractOptionPathFromLines(lines, ln, aliases); opt != "" {
						foundOpt = opt
						foundMod = nf
						foundSnip = snip
						break
					}
				}
			}

			// Fallback 2: check snippet already attached to HotspotEntry (for saved JSON profiles).
			if snip := snippetByDisplay[fr]; snip != "" {
				if opt := extractOptionPathFromSnippet(snip, nil); opt != "" {
					foundOpt = opt
					foundMod = nf
					foundSnip = snip
					break
				}
			}

			// Fallback 3: check frame symbol name (e.g. `services.foo.bar` or `config.systemd.services`).
			if opt := extractOptionPathFromFrameName(fnName); opt != "" {
				foundOpt = opt
				foundMod = nf
				foundSnip = snippetByDisplay[fr]
				break
			}
		}

		if foundOpt != "" {
			if foundMod == "" {
				foundMod, _ = findDeepestModuleFile(st.Frames, scopeByNorm)
			}
			recordOption(foundOpt, foundMod, foundSnip, st.Samples, true)
		}
	}

	// 2. Inspect Derived.TopAttributes (from NIX_COUNT_CALLS=1) for hot attribute lookups
	// inside module files (`config.<path>`, `options.<path>`, `mkOption`, or NixOS option namespaces).
	if len(r.Derived.TopAttributes) > 0 {
		type attrMatch struct {
			optPath string
			modFile string
			snippet string
			count   int64
		}
		var matches []attrMatch
		var totalAttrCount int64
		for _, at := range r.Derived.TopAttributes {
			if at.Count <= 0 {
				continue
			}
			nf, ln, _, _ := parseDisplayParts(at.Display)
			if nf == "" || ln <= 0 || isCoreNixpkgsLibFile(nf) {
				continue
			}
			diskPath := attrOrigByDisplay[at.Display]
			if diskPath == "" {
				diskPath = resolveDiskPath(nf)
			}
			if diskPath == "" {
				continue
			}
			lines := loadFileLines(diskPath)
			if len(lines) == 0 || ln > len(lines) {
				continue
			}
			aliases := loadCfgAliases(diskPath, lines)
			opt, snip := extractOptionPathFromLines(lines, ln, aliases)
			if opt == "" {
				continue
			}
			matches = append(matches, attrMatch{
				optPath: opt,
				modFile: nf,
				snippet: snip,
				count:   at.Count,
			})
			totalAttrCount += at.Count
		}

		if len(matches) > 0 && totalAttrCount > 0 {
			// Scale attribute counts into sample units when flamegraph samples exist, so Pct stays on [0, 100].
			baseSamples := mergeStackSamples
			if baseSamples <= 0 {
				baseSamples = totalModSamples
			}
			if baseSamples <= 0 && r.Flamegraph != nil {
				baseSamples = r.Flamegraph.TotalSamples
			}
			for _, m := range matches {
				estSamples := m.count
				if baseSamples > 0 {
					estSamples = int64(float64(baseSamples) * float64(m.count) / float64(totalAttrCount))
					if estSamples <= 0 {
						estSamples = 1
					}
				}
				recordOption(m.optPath, m.modFile, m.snippet, estSamples, false)
			}
		}
	}

	if len(optMap) == 0 {
		return nil
	}

	var denom int64
	if r.Flamegraph != nil && r.Flamegraph.TotalSamples > 0 {
		denom = r.Flamegraph.TotalSamples
	} else {
		for _, ag := range optMap {
			denom += ag.samples
		}
	}
	if denom <= 0 {
		denom = 1
	}

	opts := make([]OptionCost, 0, len(optMap))
	for _, ag := range optMap {
		bestMod := ""
		var bestModHits int64
		for m, c := range ag.modHits {
			if c > bestModHits || (c == bestModHits && m < bestMod) {
				bestMod = m
				bestModHits = c
			}
		}
		pct := 100.0 * float64(ag.samples) / float64(denom)
		if pct > 100.0 {
			pct = 100.0
		}
		opts = append(opts, OptionCost{
			OptionPath: ag.optionPath,
			Module:     bestMod,
			Samples:    ag.samples,
			Pct:        pct,
			Snippet:    ag.snippet,
		})
	}

	sort.Slice(opts, func(i, j int) bool {
		if opts[i].Samples != opts[j].Samples {
			return opts[i].Samples > opts[j].Samples
		}
		return opts[i].OptionPath < opts[j].OptionPath
	})
	if len(opts) > topN {
		opts = opts[:topN]
	}
	return opts
}

func stackInvolvesMerge(frames []string) bool {
	for _, fr := range frames {
		_, name := splitDisplayFrame(fr)
		low := strings.ToLower(name)
		if strings.Contains(low, "mergedefinitions") ||
			strings.Contains(low, "mergemodules") ||
			strings.Contains(low, "evaloptionvalue") ||
			strings.Contains(low, "mergeoptiondecls") ||
			strings.Contains(low, "pushdownproperties") ||
			strings.Contains(low, "dischargeproperties") {
			return true
		}
	}
	return false
}

func extractCfgAliases(lines []string) map[string]string {
	aliases := make(map[string]string)
	limit := min(len(lines), 120)
	for _, ln := range lines[:limit] {
		if m := reCfgAliasDecl.FindStringSubmatch(ln); m != nil {
			aliases[m[1]] = m[2]
		}
	}
	return aliases
}

// extractOptionPathFromLines inspects the target 1-based line and enclosing Nix attrset blocks
// in a module file to determine the concrete NixOS option path.
func extractOptionPathFromLines(lines []string, line int, cfgAliases map[string]string) (string, string) {
	if line <= 0 || line > len(lines) {
		return "", ""
	}
	rawLine := lines[line-1]
	snippet := trimOptionSnippet(rawLine)
	codeLine := stripNixLineComment(strings.TrimSpace(rawLine))

	// 1. Check direct explicit `config.<path>` or `options.<path>` on the target line.
	if m := reConfigOrOptionsPath.FindStringSubmatch(codeLine); m != nil {
		if opt := normalizeOptionPath(m[2]); opt != "" {
			return opt, snippet
		}
	}

	// 2. Check alias references like `cfg.enable` when `cfg = config.services.foo;` was declared.
	if opt := resolveAliasInSnippet(codeLine, cfgAliases); opt != "" {
		return opt, snippet
	}

	// 3. Check if the line itself assigns an option path or lives inside an enclosing
	// `config = { ... }`, `options = { ... }`, or `mkOption { ... }` block.
	lineLHS := extractLineAttrLHS(codeLine)
	lineIsMkOption := isMkOptionLine(codeLine)

	// If the line itself is a full known NixOS option assignment (e.g. `services.nginx.enable = true;`
	// or `environment.systemPackages = [ ... ];`) or `options.<x> = mkOption`, accept immediately.
	if lineLHS != "" {
		if cleaned, explicit := stripConfigOptionsPrefix(lineLHS); explicit && cleaned != "" {
			return cleaned, snippet
		}
		if isKnownOptionPath(lineLHS) {
			return lineLHS, snippet
		}
	}

	// Walk upward to collect enclosing attribute-set / list blocks (`{` / `[` with unclosed depth).
	var ancestors []string
	insideMkOption := lineIsMkOption
	explicitContext := false
	braceDepth := 0   // positive when we have seen more `}` than `{` scanning backward
	bracketDepth := 0 // positive when we have seen more `]` than `[` scanning backward

	// Start with any closing delimiters on the current line itself? No — start above line-1
	// so enclosing blocks opened on earlier lines are matched when net open > 0.
	minScan := max(0, line-1-80)
	for i := line - 2; i >= minScan; i-- {
		cur := stripNixLineComment(strings.TrimSpace(lines[i]))
		if cur == "" {
			continue
		}
		opens, closes, bOpens, bCloses := countNixDelims(cur)
		braceDepth += closes - opens
		bracketDepth += bCloses - bOpens

		if braceDepth < 0 || bracketDepth < 0 {
			// This line opened an enclosing `{` or `[` block!
			if braceDepth < 0 {
				braceDepth = 0
			}
			if bracketDepth < 0 {
				bracketDepth = 0
			}
			if isMkOptionLine(cur) {
				insideMkOption = true
			}
			if lhs := extractLineAttrLHS(cur); lhs != "" {
				if lhs == "config" || lhs == "options" || strings.HasPrefix(lhs, "config.") || strings.HasPrefix(lhs, "options.") {
					explicitContext = true
				}
				ancestors = append(ancestors, lhs)
				// Stop once we reach a top-level `config` / `options` block.
				if lhs == "config" || lhs == "options" {
					break
				}
			}
		}
	}

	// Reverse ancestors so they go outermost -> innermost.
	for l, r := 0, len(ancestors)-1; l < r; l, r = l+1, r-1 {
		ancestors[l], ancestors[r] = ancestors[r], ancestors[l]
	}

	// Combine ancestors + current line LHS (unless current line is a mkOption metadata attr like `type = ...;`).
	parts := make([]string, 0, len(ancestors)+1)
	parts = append(parts, ancestors...)
	if lineLHS != "" && !(insideMkOption && mkOptionMetaAttrs[lineLHS]) {
		parts = append(parts, lineLHS)
	}

	if len(parts) > 0 {
		joined := strings.Join(parts, ".")
		cleaned, stripped := stripConfigOptionsPrefix(joined)
		if stripped {
			explicitContext = true
		}
		if explicitContext || insideMkOption || isKnownOptionPath(cleaned) {
			if opt := normalizeOptionPath(cleaned); opt != "" {
				return opt, snippet
			}
		}
	}

	// 4. Final fallback: scan target line for any known NixOS namespace path (e.g. `services.foo.bar`).
	if opt := extractOptionPathFromSnippet(codeLine, cfgAliases); opt != "" {
		return opt, snippet
	}

	return "", ""
}

func extractOptionPathFromSnippet(snippet string, cfgAliases map[string]string) string {
	code := stripNixLineComment(strings.TrimSpace(snippet))
	if code == "" {
		return ""
	}
	if m := reConfigOrOptionsPath.FindStringSubmatch(code); m != nil {
		if opt := normalizeOptionPath(m[2]); opt != "" {
			return opt
		}
	}
	if opt := resolveAliasInSnippet(code, cfgAliases); opt != "" {
		return opt
	}
	if lhs := extractLineAttrLHS(code); lhs != "" {
		if cleaned, explicit := stripConfigOptionsPrefix(lhs); explicit && cleaned != "" {
			return normalizeOptionPath(cleaned)
		}
		if isMkOptionLine(code) || isKnownOptionPath(lhs) {
			if opt := normalizeOptionPath(lhs); opt != "" {
				return opt
			}
		}
	}
	if m := reKnownOptionPath.FindStringSubmatch(code); m != nil {
		if opt := normalizeOptionPath(m[1]); opt != "" {
			return opt
		}
	}
	return ""
}

func extractOptionPathFromErrorContext(frame string) string {
	if frame == "" {
		return ""
	}
	if m := reEvalOptionCtx.FindStringSubmatch(frame); m != nil {
		if opt := normalizeOptionPath(m[1]); opt != "" {
			return opt
		}
	}
	if m := reAddErrCtxOption.FindStringSubmatch(frame); m != nil {
		if opt := normalizeOptionPath(m[1]); opt != "" {
			return opt
		}
	}
	return ""
}

func extractOptionPathFromFrameName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || strings.HasPrefix(name, "primop") {
		return ""
	}
	if cleaned, explicit := stripConfigOptionsPrefix(name); explicit && cleaned != "" {
		return normalizeOptionPath(cleaned)
	}
	if isKnownOptionPath(name) {
		return normalizeOptionPath(name)
	}
	return ""
}

func resolveAliasInSnippet(code string, aliases map[string]string) string {
	for alias, prefix := range aliases {
		needle := alias + "."
		idx := strings.Index(code, needle)
		if idx < 0 {
			continue
		}
		if idx > 0 {
			prev := code[idx-1]
			if (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') || prev == '_' || prev == '.' {
				continue
			}
		}
		rest := code[idx+len(needle):]
		var seg strings.Builder
		for i := 0; i < len(rest); i++ {
			c := rest[i]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.' {
				seg.WriteByte(c)
			} else {
				break
			}
		}
		tail := strings.Trim(seg.String(), ".")
		if tail != "" {
			return normalizeOptionPath(prefix + "." + tail)
		}
		return normalizeOptionPath(prefix)
	}
	return ""
}

func extractLineAttrLHS(codeLine string) string {
	m := reNixAttrAssignLHS.FindStringSubmatch(codeLine)
	if m == nil {
		return ""
	}
	lhs := strings.TrimSpace(m[1])
	first := strings.SplitN(lhs, ".", 2)[0]
	if ignoredOptionLeadingTokens[first] {
		return ""
	}
	return lhs
}

func isMkOptionLine(codeLine string) bool {
	return strings.Contains(codeLine, "mkOption") ||
		strings.Contains(codeLine, "mkEnableOption") ||
		strings.Contains(codeLine, "mkPackageOption")
}

func stripConfigOptionsPrefix(path string) (string, bool) {
	path = strings.TrimSpace(path)
	if path == "config" || path == "options" {
		return "", true
	}
	if strings.HasPrefix(path, "config.") {
		return strings.TrimPrefix(path, "config."), true
	}
	if strings.HasPrefix(path, "options.") {
		return strings.TrimPrefix(path, "options."), true
	}
	return path, false
}

func isKnownOptionPath(path string) bool {
	if !strings.Contains(path, ".") {
		return false
	}
	first := strings.SplitN(path, ".", 2)[0]
	return knownOptionNamespaces[first]
}

func normalizeOptionPath(path string) string {
	path = strings.TrimSpace(path)
	path, _ = stripConfigOptionsPrefix(path)
	path = strings.Trim(path, ".")
	if path == "" {
		return ""
	}
	// Collapse overly deep paths (e.g. inside sub-sub-attrs) to at most 4 segments for crisp grouping.
	rawSegs := splitOptionSegments(path)
	segs := make([]string, 0, len(rawSegs))
	for _, s := range rawSegs {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		segs = append(segs, s)
	}
	if len(segs) == 0 {
		return ""
	}
	first := strings.Trim(segs[0], `"`)
	if ignoredOptionLeadingTokens[first] || first == "config" || first == "options" || first == "cfg" {
		return ""
	}
	if len(segs) == 1 && noisyBareOptionNames[first] {
		return ""
	}
	if len(segs) > 4 {
		segs = segs[:4]
	}
	return strings.Join(segs, ".")
}

func splitOptionSegments(path string) []string {
	var segs []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(path); i++ {
		c := path[i]
		if c == '"' {
			inQuote = !inQuote
			cur.WriteByte(c)
			continue
		}
		if c == '.' && !inQuote {
			segs = append(segs, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		segs = append(segs, cur.String())
	}
	return segs
}

func stripNixLineComment(s string) string {
	inStr := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inStr {
			escaped = true
			continue
		}
		if c == '"' {
			inStr = !inStr
			continue
		}
		if c == '#' && !inStr {
			return strings.TrimSpace(s[:i])
		}
	}
	return s
}

func countNixDelims(s string) (braceOpen, braceClose, bracketOpen, bracketClose int) {
	inStr := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inStr {
			escaped = true
			continue
		}
		if c == '"' {
			inStr = !inStr
			continue
		}
		if inStr {
			continue
		}
		switch c {
		case '{':
			braceOpen++
		case '}':
			braceClose++
		case '[':
			bracketOpen++
		case ']':
			bracketClose++
		}
	}
	return
}

func trimOptionSnippet(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 120 {
		return s[:117] + "..."
	}
	return s
}
