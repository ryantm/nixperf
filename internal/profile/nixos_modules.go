package profile

import (
	"fmt"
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

// NixOSModuleSummary holds auto-detected NixOS / Home Manager / nix-darwin / lib.evalModules attribution.
type NixOSModuleSummary struct {
	Detected           bool           `json:"detected"`
	DetectionReason    string         `json:"detection_reason,omitempty"`
	TotalModuleSamples int64          `json:"total_module_samples"`
	ModuleSharePct     float64        `json:"module_share_pct"`
	PhaseBreakdown     []ModulePhase  `json:"phase_breakdown,omitempty"`
	TopModules         []ModuleCost   `json:"top_modules,omitempty"`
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

	phaseSamples := make(map[string]int64)
	type modAgg struct {
		module   string
		scope    string
		samples  int64
		byPhase  map[string]int64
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
		if file == "" || file == "<expr>" || strings.HasPrefix(file, "primop") || strings.HasPrefix(file, "<root>") {
			continue
		}
		if isCoreNixpkgsLibFile(file) {
			continue
		}
		sc := scopeByNorm[file]
		if sc == "" {
			sc = inferFrameScope(frames[i])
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
