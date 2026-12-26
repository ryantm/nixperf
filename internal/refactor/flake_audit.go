package refactor

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// RiskLevel classifies the binary-cache miss / evaluation breakage risk of adding `.follows`.
type RiskLevel string

const (
	RiskLow     RiskLevel = "LOW"     // < 7 days apart
	RiskMedium  RiskLevel = "MEDIUM"  // 7–30 days apart
	RiskHigh    RiskLevel = "HIGH"    // > 30 days apart
	RiskUnknown RiskLevel = "UNKNOWN" // missing lastModified timestamp
)

// Estimated eval RAM saved per eliminated duplicate nixpkgs fixpoint evaluation.
const (
	CppNixRAMMinPerNixpkgsMiB = 150
	CppNixRAMMaxPerNixpkgsMiB = 350
	IetsRAMMinPerNixpkgsMiB   = 80
	IetsRAMMaxPerNixpkgsMiB   = 180
)

// FlakeAuditReport is a strictly advisory simulation of `.follows` deduplication on a flake.lock.
// It NEVER modifies flake.nix or flake.lock (PERF078 is advisory-only).
type FlakeAuditReport struct {
	LockPath                string                 `json:"lock_path"`
	AdvisoryOnly            bool                   `json:"advisory_only"`
	TotalNodes              int                    `json:"total_nodes"`
	RootNixpkgsNode         string                 `json:"root_nixpkgs_node,omitempty"`
	RootNixpkgsRev          string                 `json:"root_nixpkgs_rev,omitempty"`
	RootNixpkgsLastModified int64                  `json:"root_nixpkgs_last_modified,omitempty"`
	TotalNixpkgsNodes       int                    `json:"total_nixpkgs_nodes"`
	DistinctNixpkgsRevs     int                    `json:"distinct_nixpkgs_revs"`
	DuplicateNixpkgsCount   int                    `json:"duplicate_nixpkgs_count"`
	SuppressedNixpkgsCount  int                    `json:"suppressed_nixpkgs_count,omitempty"`
	TestFixtureNixpkgsCount int                    `json:"test_fixture_nixpkgs_count,omitempty"`
	EstimatedRAMSaveCppMin  int                    `json:"estimated_ram_save_cpp_nix_min_mib"`
	EstimatedRAMSaveCppMax  int                    `json:"estimated_ram_save_cpp_nix_max_mib"`
	EstimatedRAMSaveIetsMin int                    `json:"estimated_ram_save_iets_min_mib"`
	EstimatedRAMSaveIetsMax int                    `json:"estimated_ram_save_iets_max_mib"`
	NixpkgsDuplicates       []DuplicateInputAdvice `json:"nixpkgs_duplicates"`
	SuppressedDuplicates    []DuplicateInputAdvice `json:"suppressed_duplicates,omitempty"`
	TestFixtureDuplicates   []DuplicateInputAdvice `json:"test_fixture_duplicates,omitempty"`
	OtherDuplicates         []DuplicateInputGroup  `json:"other_duplicates,omitempty"`
}

// DuplicateInputAdvice describes one transitive duplicate nixpkgs edge and its `.follows` risk/impact.
type DuplicateInputAdvice struct {
	DirectInput       string    `json:"direct_input"`
	InputPath         string    `json:"input_path"`
	TargetNode        string    `json:"target_node"`
	Rev               string    `json:"rev,omitempty"`
	RevShort          string    `json:"rev_short,omitempty"`
	LastModified      int64     `json:"last_modified,omitempty"`
	LastModifiedISO   string    `json:"last_modified_iso,omitempty"`
	AgeDeltaDays      float64   `json:"age_delta_days"`
	AgeDirection      string    `json:"age_direction"` // "older", "newer", "same", "unknown"
	Risk              RiskLevel `json:"risk"`
	RiskReason        string    `json:"risk_reason"`
	SharedConsumers   int       `json:"shared_consumers"`
	SuggestedFollows  string    `json:"suggested_follows"`
	SourceDescription string    `json:"source_description,omitempty"`
	Suppressed        bool      `json:"suppressed,omitempty"`
	SuppressionReason string    `json:"suppression_reason,omitempty"`
	IsTestFixture     bool      `json:"is_test_fixture,omitempty"`
	FixtureReason     string    `json:"fixture_reason,omitempty"`
}

// DuplicateInputGroup summarizes duplicated non-nixpkgs inputs (e.g., home-manager, systems, flake-utils, flake-parts).
type DuplicateInputGroup struct {
	Family           string   `json:"family"`
	TotalNodes       int      `json:"total_nodes"`
	DistinctRevs     int      `json:"distinct_revs"`
	Nodes            []string `json:"nodes"`
	RootInputName    string   `json:"root_input_name,omitempty"`
	MaxAgeDeltaDays  float64  `json:"max_age_delta_days,omitempty"`
	SuggestedFollows []string `json:"suggested_follows,omitempty"`
}

type flakeLockSchema struct {
	Version int                      `json:"version"`
	Root    string                   `json:"root"`
	Nodes   map[string]flakeLockNode `json:"nodes"`
}

type flakeLockNode struct {
	Flake  *bool                      `json:"flake,omitempty"`
	Inputs map[string]json.RawMessage `json:"inputs"`
	Locked *flakeLockLocked           `json:"locked"`
}

type flakeLockLocked struct {
	Type         string `json:"type"`
	Owner        string `json:"owner"`
	Repo         string `json:"repo"`
	Rev          string `json:"rev"`
	URL          string `json:"url"`
	NarHash      string `json:"narHash"`
	LastModified int64  `json:"lastModified"`
}

// AuditFlakeLock reads lockPath (strictly read-only) and simulates `.follows` deduplication impact.
// If a sibling `flake.nix` exists alongside `flake.lock`, it is read (strictly read-only) to honor
// `# nixperf: ignore[PERF078]` / `# nixperf: ignore-file[PERF078]` comments consistently with `lint`.
// HARD CONSTRAINT: Never modifies flake.nix, flake.lock, or any file on disk.
func AuditFlakeLock(lockPath string) (*FlakeAuditReport, error) {
	data, err := os.ReadFile(lockPath)
	if err != nil {
		return nil, err
	}
	var flakeNixData []byte
	sibling := filepath.Join(filepath.Dir(lockPath), "flake.nix")
	if src, readErr := os.ReadFile(sibling); readErr == nil {
		flakeNixData = src
	}
	return AuditFlakeLockWithFlakeNix(lockPath, data, flakeNixData)
}

// AuditFlakeLockBytes parses flake.lock JSON bytes and produces an advisory impact report.
func AuditFlakeLockBytes(lockPath string, data []byte) (*FlakeAuditReport, error) {
	return AuditFlakeLockWithFlakeNix(lockPath, data, nil)
}

// AuditFlakeLockWithFlakeNix parses flake.lock JSON bytes and optional sibling flake.nix source
// (strictly read-only) to honor `# nixperf: ignore[PERF078]` suppressions and exclude unused
// test-fixture inputs from RAM savings estimates.
func AuditFlakeLockWithFlakeNix(lockPath string, data []byte, flakeNixData []byte) (*FlakeAuditReport, error) {
	var lock flakeLockSchema
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, fmt.Errorf("parse %s: %w", lockPath, err)
	}
	if len(lock.Nodes) == 0 {
		return nil, fmt.Errorf("parse %s: empty nodes map", lockPath)
	}
	rootKey := lock.Root
	if rootKey == "" {
		rootKey = "root"
	}
	rootNode, ok := lock.Nodes[rootKey]
	if !ok {
		return nil, fmt.Errorf("parse %s: root node %q not found", lockPath, rootKey)
	}

	rep := &FlakeAuditReport{
		LockPath:          lockPath,
		AdvisoryOnly:      true,
		TotalNodes:        len(lock.Nodes),
		NixpkgsDuplicates: []DuplicateInputAdvice{},
	}

	// Count total non-root nodes and locate root's canonical nixpkgs node.
	if raw, ok := rootNode.Inputs["nixpkgs"]; ok {
		rep.RootNixpkgsNode = resolveLockInput(&lock, raw, 0)
	}
	if rep.RootNixpkgsNode != "" {
		if rn, ok := lock.Nodes[rep.RootNixpkgsNode]; ok && rn.Locked != nil {
			rep.RootNixpkgsRev = rn.Locked.Rev
			rep.RootNixpkgsLastModified = rn.Locked.LastModified
		}
	}

	// Count all nixpkgs nodes and distinct revisions in the lockfile.
	nixpkgsNodes := make(map[string]bool)
	nixpkgsRevs := make(map[string]bool)
	for name, node := range lock.Nodes {
		if name == rootKey {
			continue
		}
		if isFullNixpkgsNode(name, node) {
			nixpkgsNodes[name] = true
			revKey := nodeRevKey(name, node)
			nixpkgsRevs[revKey] = true
		}
	}
	rep.TotalNixpkgsNodes = len(nixpkgsNodes)
	rep.DistinctNixpkgsRevs = len(nixpkgsRevs)

	// Map each node to how many edges across the lockfile reference it.
	consumerCount := make(map[string]int)
	for name, node := range lock.Nodes {
		if name == rootKey {
			continue
		}
		for _, raw := range node.Inputs {
			target := resolveLockInput(&lock, raw, 0)
			if target != "" {
				consumerCount[target]++
			}
		}
	}

	// Discover every reachable duplicate nixpkgs edge from root via BFS.
	type edgeRec struct {
		directInput string
		path        []string
		nodePath    []string
		targetNode  string
		isFollows   bool
	}
	var directPinEdges []edgeRec
	var followsEdges []edgeRec
	seenEdgePath := make(map[string]bool)
	directPinnedTargets := make(map[string]bool)

	directNames := sortedMapKeys(rootNode.Inputs)
	for _, direct := range directNames {
		if direct == "nixpkgs" {
			continue
		}
		dNodeKey := resolveLockInput(&lock, rootNode.Inputs[direct], 0)
		if dNodeKey == "" {
			continue
		}
		type qItem struct {
			nodeKey  string
			path     []string
			nodePath []string
		}
		visited := map[string]bool{dNodeKey: true}
		queue := []qItem{{nodeKey: dNodeKey, path: []string{direct}, nodePath: []string{dNodeKey}}}

		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			curNode, ok := lock.Nodes[cur.nodeKey]
			if !ok || len(curNode.Inputs) == 0 {
				continue
			}
			for _, sub := range sortedMapKeys(curNode.Inputs) {
				raw := curNode.Inputs[sub]
				targetKey := resolveLockInput(&lock, raw, 0)
				if targetKey == "" || targetKey == rep.RootNixpkgsNode {
					continue
				}
				tNode, ok := lock.Nodes[targetKey]
				if !ok {
					continue
				}
				nextPath := append(append([]string(nil), cur.path...), sub)
				nextNodePath := append(append([]string(nil), cur.nodePath...), targetKey)
				if isFullNixpkgsNode(targetKey, tNode) && (sub == "nixpkgs" || strings.HasPrefix(sub, "nixpkgs")) {
					// Same exact revision as root nixpkgs => already deduplicated revision-wise.
					if rep.RootNixpkgsRev != "" && tNode.Locked != nil && tNode.Locked.Rev == rep.RootNixpkgsRev {
						continue
					}
					pathStr := formatFollowsInputPath(nextPath)
					if seenEdgePath[pathStr] {
						continue
					}
					seenEdgePath[pathStr] = true
					isFol := isFollowsArray(raw)
					rec := edgeRec{
						directInput: direct,
						path:        nextPath,
						nodePath:    nextNodePath,
						targetNode:  targetKey,
						isFollows:   isFol,
					}
					if !isFol {
						directPinEdges = append(directPinEdges, rec)
						directPinnedTargets[targetKey] = true
					} else {
						followsEdges = append(followsEdges, rec)
					}
					continue
				}
				if !visited[targetKey] && len(nextPath) <= 5 {
					visited[targetKey] = true
					queue = append(queue, qItem{nodeKey: targetKey, path: nextPath, nodePath: nextNodePath})
				}
			}
		}
	}

	// Prefer direct pinning edges (one `.follows` on the pinning node cascades to all its followers).
	// Include a follows edge only if its target node had no direct pinning edge discovered.
	chosenEdges := append([]edgeRec(nil), directPinEdges...)
	addedTargets := make(map[string]bool)
	for _, e := range chosenEdges {
		addedTargets[e.targetNode] = true
	}
	for _, e := range followsEdges {
		if !directPinnedTargets[e.targetNode] && !addedTargets[e.targetNode] {
			chosenEdges = append(chosenEdges, e)
			addedTargets[e.targetNode] = true
		}
	}

	// Parse sibling flake.nix `# nixperf: ignore[PERF078]` suppressions (if provided).
	suppressAll, suppressedInputs := parseFlakeNixPERF078Suppressions(flakeNixData)

	// Build DuplicateInputAdvice entries, separating suppressed inputs and unused test-fixture inputs
	// so RAM savings estimates reflect realistic, actionable duplicate Nixpkgs evaluations.
	activeDupRevs := make(map[string]bool)
	suppressedDupRevs := make(map[string]bool)
	fixtureDupRevs := make(map[string]bool)

	for _, e := range chosenEdges {
		tNode := lock.Nodes[e.targetNode]
		rev := ""
		revShort := e.targetNode
		var lastMod int64
		var lastModISO string
		var srcDesc string
		if tNode.Locked != nil {
			rev = tNode.Locked.Rev
			if len(rev) >= 7 {
				revShort = rev[:7]
			} else if rev != "" {
				revShort = rev
			}
			lastMod = tNode.Locked.LastModified
			if lastMod > 0 {
				lastModISO = time.Unix(lastMod, 0).UTC().Format("2006-01-02")
			}
			srcDesc = describeLockedSource(tNode.Locked)
		}
		revKey := nodeRevKey(e.targetNode, tNode)

		deltaDays, direction, risk, riskReason := classifyAgeRisk(rep.RootNixpkgsLastModified, lastMod)
		inputPath := formatFollowsInputPath(e.path)
		followsTarget := "nixpkgs"
		if rep.RootNixpkgsNode == "" {
			followsTarget = "nixpkgs"
		}
		snippet := fmt.Sprintf("inputs.%s.follows = %q;", inputPath, followsTarget)

		isFixture, fixtureReason := classifyNixpkgsTestFixture(&lock, e.path, e.nodePath, e.targetNode)
		suppressed := suppressAll
		suppReason := ""
		if suppressAll {
			suppReason = "suppressed via flake.nix `# nixperf: ignore-file[PERF078]`"
		} else if reason, ok := suppressedInputs[e.directInput]; ok {
			suppressed = true
			suppReason = reason
		}

		adv := DuplicateInputAdvice{
			DirectInput:       e.directInput,
			InputPath:         inputPath,
			TargetNode:        e.targetNode,
			Rev:               rev,
			RevShort:          revShort,
			LastModified:      lastMod,
			LastModifiedISO:   lastModISO,
			AgeDeltaDays:      math.Round(deltaDays*10) / 10,
			AgeDirection:      direction,
			Risk:              risk,
			RiskReason:        riskReason,
			SharedConsumers:   consumerCount[e.targetNode],
			SuggestedFollows:  snippet,
			SourceDescription: srcDesc,
			Suppressed:        suppressed,
			SuppressionReason: suppReason,
			IsTestFixture:     isFixture,
			FixtureReason:     fixtureReason,
		}

		switch {
		case suppressed:
			suppressedDupRevs[revKey] = true
			rep.SuppressedDuplicates = append(rep.SuppressedDuplicates, adv)
		case isFixture:
			fixtureDupRevs[revKey] = true
			rep.TestFixtureDuplicates = append(rep.TestFixtureDuplicates, adv)
		default:
			activeDupRevs[revKey] = true
			rep.NixpkgsDuplicates = append(rep.NixpkgsDuplicates, adv)
		}
	}

	sortAdvice := func(list []DuplicateInputAdvice) {
		sort.Slice(list, func(i, j int) bool {
			ri, rj := riskOrder(list[i].Risk), riskOrder(list[j].Risk)
			if ri != rj {
				return ri < rj
			}
			return list[i].InputPath < list[j].InputPath
		})
	}
	sortAdvice(rep.NixpkgsDuplicates)
	sortAdvice(rep.SuppressedDuplicates)
	sortAdvice(rep.TestFixtureDuplicates)

	rep.DuplicateNixpkgsCount = len(activeDupRevs)
	rep.SuppressedNixpkgsCount = len(suppressedDupRevs)
	rep.TestFixtureNixpkgsCount = len(fixtureDupRevs)
	rep.EstimatedRAMSaveCppMin = rep.DuplicateNixpkgsCount * CppNixRAMMinPerNixpkgsMiB
	rep.EstimatedRAMSaveCppMax = rep.DuplicateNixpkgsCount * CppNixRAMMaxPerNixpkgsMiB
	rep.EstimatedRAMSaveIetsMin = rep.DuplicateNixpkgsCount * IetsRAMMinPerNixpkgsMiB
	rep.EstimatedRAMSaveIetsMax = rep.DuplicateNixpkgsCount * IetsRAMMaxPerNixpkgsMiB

	// Discover other duplicated large / common inputs (home-manager, flake-utils, flake-parts, systems, nixpkgs-lib, etc.).
	rep.OtherDuplicates = findOtherDuplicateInputs(&lock, rootKey, rootNode)

	return rep, nil
}

var reNixpkgsTestFixtureName = regexp.MustCompile(`^nixpkgs-(?:regression|tests?|bench|ci|old|compat|check|docs|dev|\d{2}[-.]\d{2})(?:_\d+)?$`)

// classifyNixpkgsTestFixture identifies unused/indirect test-fixture nixpkgs inputs
// (such as `nixpkgs-regression`, `nixpkgs-23-11`, or indirect inputs nested under a transitive
// `nix` flake) so they are distinguished from active duplicate Nixpkgs evaluations in RAM estimates.
func classifyNixpkgsTestFixture(lock *flakeLockSchema, path []string, nodePath []string, targetNode string) (bool, string) {
	if len(path) == 0 {
		return false, ""
	}
	sub := strings.ToLower(path[len(path)-1])
	tLow := strings.ToLower(targetNode)
	if reNixpkgsTestFixtureName.MatchString(sub) || reNixpkgsTestFixtureName.MatchString(tLow) {
		return true, fmt.Sprintf("unused/historical test-fixture input (`%s`)", path[len(path)-1])
	}
	// Check whether this edge passes transitively through a `nix` flake node (e.g. determinate.inputs.nix.inputs.*).
	if len(path) >= 3 {
		for i := 1; i < len(path)-1; i++ {
			segLow := strings.ToLower(path[i])
			isNixFlake := segLow == "nix"
			if !isNixFlake && i < len(nodePath) {
				if n, ok := lock.Nodes[nodePath[i]]; ok && n.Locked != nil {
					lrepo := strings.ToLower(n.Locked.Repo)
					lowner := strings.ToLower(n.Locked.Owner)
					if (lrepo == "nix" || lrepo == "nix-src") && (lowner == "nixos" || lowner == "determinatesystems") {
						isNixFlake = true
					}
				}
			}
			if isNixFlake {
				return true, fmt.Sprintf("indirect input under transitive `%s` flake (`%s`)", path[i], path[len(path)-1])
			}
		}
	}
	return false, ""
}

// parseFlakeNixPERF078Suppressions parses `# nixperf: ignore[PERF078]` and
// `# nixperf: ignore-file[PERF078]` comments from flake.nix (strictly read-only).
func parseFlakeNixPERF078Suppressions(flakeNixData []byte) (suppressAll bool, suppressedInputs map[string]string) {
	suppressedInputs = make(map[string]string)
	if len(flakeNixData) == 0 {
		return false, suppressedInputs
	}
	f := nixparse.ParseBytes("flake.nix", flakeNixData)
	if f == nil || f.Root == nil {
		return false, suppressedInputs
	}

	lineReason := make(map[int]string)
	for _, c := range f.Comments {
		txt := c.Text
		if strings.HasPrefix(txt, "#") {
			txt = strings.TrimSpace(txt[1:])
		} else if strings.HasPrefix(txt, "/*") && strings.HasSuffix(txt, "*/") {
			txt = strings.TrimSpace(txt[2 : len(txt)-2])
		}
		idx := strings.Index(txt, "nixperf:")
		if idx < 0 {
			continue
		}
		rest := strings.TrimSpace(txt[idx+len("nixperf:"):])
		switch {
		case strings.HasPrefix(rest, "ignore-file"):
			if matchesPERF078Bracket(rest[len("ignore-file"):]) {
				return true, suppressedInputs
			}
		case strings.HasPrefix(rest, "ignore"):
			if !matchesPERF078Bracket(rest[len("ignore"):]) {
				continue
			}
			lineText := f.LineText(c.Line)
			col := f.Lines.LineCol(c.Span.Start).Col
			prefix := ""
			if col > 1 && col-1 <= len(lineText) {
				prefix = strings.TrimSpace(lineText[:col-1])
			}
			targetLine := c.Line
			if prefix == "" {
				targetLine = c.EndLn + 1
			}
			lineReason[targetLine] = txt
		}
	}
	if len(lineReason) == 0 {
		return false, suppressedInputs
	}

	// Collect line spans of top-level `inputs.<name>` bindings in flake.nix.
	as, ok := nixparse.UnwrapParen(f.Root).(*nixparse.AttrSetExpr)
	if !ok {
		return false, suppressedInputs
	}
	checkSpan := func(sp nixparse.Span) (string, bool) {
		startLn := f.Lines.LineCol(sp.Start).Line
		endLn := f.Lines.LineCol(sp.End).Line
		for ln := startLn; ln <= endLn; ln++ {
			if reason, ok := lineReason[ln]; ok {
				return reason, true
			}
		}
		return "", false
	}

	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) == 0 || ab.Path[0].IsDynamic || ab.Path[0].Static != "inputs" {
			continue
		}
		if len(ab.Path) >= 2 && !ab.Path[1].IsDynamic {
			// `inputs.foo.url = ...;` or `inputs.foo = { ... };`
			name := ab.Path[1].Static
			if reason, ok := checkSpan(ab.Span); ok {
				suppressedInputs[name] = reason
			}
			continue
		}
		if len(ab.Path) == 1 {
			// `inputs = { foo.url = ...; };`
			startLn := f.Lines.LineCol(ab.Span.Start).Line
			if _, ok := lineReason[startLn]; ok {
				return true, suppressedInputs
			}
			if inner, ok := nixparse.UnwrapParen(ab.Value).(*nixparse.AttrSetExpr); ok {
				for _, ib := range inner.Bindings {
					iab, ok := ib.(*nixparse.AttrBinding)
					if !ok || len(iab.Path) == 0 || iab.Path[0].IsDynamic {
						continue
					}
					name := iab.Path[0].Static
					if reason, ok := checkSpan(iab.Span); ok {
						suppressedInputs[name] = reason
					}
				}
			}
		}
	}
	return false, suppressedInputs
}

func matchesPERF078Bracket(s string) bool {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[") {
		return true // bare `ignore` / `ignore-file` suppresses all rules
	}
	end := strings.Index(s, "]")
	if end < 0 {
		return false
	}
	inner := s[1:end]
	if strings.TrimSpace(inner) == "" {
		return true
	}
	for _, p := range strings.Split(inner, ",") {
		tok := strings.ToUpper(strings.TrimSpace(p))
		if tok == "PERF078" || tok == "DUPLICATE-NIXPKGS-FLAKE-INPUT" {
			return true
		}
	}
	return false
}

func resolveLockInput(lock *flakeLockSchema, raw json.RawMessage, depth int) string {
	if depth > 32 || len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil && s != "" {
		return s
	}
	var path []string
	if err := json.Unmarshal(raw, &path); err == nil && len(path) > 0 {
		cur := lock.Root
		if cur == "" {
			cur = "root"
		}
		for _, seg := range path {
			node, ok := lock.Nodes[cur]
			if !ok {
				return ""
			}
			nextRaw, ok := node.Inputs[seg]
			if !ok {
				return ""
			}
			cur = resolveLockInput(lock, nextRaw, depth+1)
			if cur == "" {
				return ""
			}
		}
		return cur
	}
	return ""
}

func isFollowsArray(raw json.RawMessage) bool {
	var path []string
	return json.Unmarshal(raw, &path) == nil && len(path) > 0
}

// isFullNixpkgsNode distinguishes full Nixpkgs inputs from lightweight `nixpkgs.lib` nodes.
func isFullNixpkgsNode(name string, node flakeLockNode) bool {
	lname := strings.ToLower(name)
	if lname == "nixpkgs-lib" || strings.HasPrefix(lname, "nixpkgs-lib_") || strings.HasPrefix(lname, "nixpkgs.lib") {
		return false
	}
	if node.Locked != nil {
		lrepo := strings.ToLower(node.Locked.Repo)
		if lrepo == "nixpkgs.lib" || lrepo == "nixpkgs-lib" {
			return false
		}
		if lrepo == "nixpkgs" || lrepo == "nixpkgs-weekly" {
			return true
		}
		lurl := strings.ToLower(node.Locked.URL)
		if strings.Contains(lurl, "nixpkgs") && !strings.Contains(lurl, "nixpkgs.lib") && !strings.Contains(lurl, "nixpkgs-lib") {
			return true
		}
	}
	return lname == "nixpkgs" || strings.HasPrefix(lname, "nixpkgs_") || strings.HasPrefix(lname, "nixpkgs-")
}

func nodeRevKey(name string, node flakeLockNode) string {
	if node.Locked != nil {
		if node.Locked.Rev != "" {
			return node.Locked.Rev
		}
		if node.Locked.NarHash != "" {
			return node.Locked.NarHash
		}
	}
	return name
}

func classifyAgeRisk(rootMod, dupMod int64) (float64, string, RiskLevel, string) {
	if rootMod <= 0 || dupMod <= 0 {
		return 0, "unknown", RiskUnknown, "Missing lastModified timestamp; test builds before adopting .follows."
	}
	diffSec := float64(rootMod - dupMod)
	absDays := math.Abs(diffSec) / 86400.0
	dir := "same"
	if diffSec > 0 {
		dir = "older"
	} else if diffSec < 0 {
		dir = "newer"
	}
	switch {
	case absDays < 7:
		return absDays, dir, RiskLow, fmt.Sprintf("%.1f days %s than root nixpkgs (<7d): low cache-miss and breakage risk.", absDays, dir)
	case absDays <= 30:
		return absDays, dir, RiskMedium, fmt.Sprintf("%.1f days %s than root nixpkgs (7–30d): moderate version drift / binary-cache miss risk.", absDays, dir)
	default:
		return absDays, dir, RiskHigh, fmt.Sprintf("%.1f days %s than root nixpkgs (>30d): high cache-miss or evaluation breakage risk; verify builds carefully.", absDays, dir)
	}
}

func riskOrder(r RiskLevel) int {
	switch r {
	case RiskLow:
		return 0
	case RiskMedium:
		return 1
	case RiskHigh:
		return 2
	default:
		return 3
	}
}

func describeLockedSource(l *flakeLockLocked) string {
	if l == nil {
		return ""
	}
	if l.Owner != "" && l.Repo != "" {
		return l.Type + ":" + l.Owner + "/" + l.Repo
	}
	if l.URL != "" {
		return l.URL
	}
	return l.Type
}

func formatFollowsInputPath(path []string) string {
	parts := make([]string, len(path))
	for i, seg := range path {
		parts[i] = formatNixAttrSeg(seg)
	}
	return strings.Join(parts, ".inputs.")
}

func formatNixAttrSeg(s string) string {
	if isValidBareNixIdent(s) {
		return s
	}
	return fmt.Sprintf("%q", s)
}

func sortedMapKeys(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func canonicalInputFamily(name string, node flakeLockNode) string {
	if isFullNixpkgsNode(name, node) {
		return "" // handled in NixpkgsDuplicates
	}
	if node.Locked != nil {
		lrepo := strings.ToLower(node.Locked.Repo)
		lowner := strings.ToLower(node.Locked.Owner)
		switch {
		case lrepo == "home-manager":
			return "home-manager"
		case lrepo == "flake-utils" || lrepo == "flake-utils-plus":
			return lrepo
		case lrepo == "flake-parts":
			return "flake-parts"
		case lrepo == "nixpkgs.lib":
			return "nixpkgs-lib"
		case lrepo == "flake-compat":
			return "flake-compat"
		case lowner == "nix-systems":
			return "systems"
		}
		if lowner != "" && lrepo != "" {
			return lrepo
		}
	}
	// Strip numeric lockfile disambiguation suffix (_2, _3, ...).
	base := stripLockSuffix(name)
	switch base {
	case "home-manager", "flake-utils", "flake-parts", "systems", "nixpkgs-lib", "flake-compat":
		return base
	}
	return ""
}

func stripLockSuffix(name string) string {
	idx := strings.LastIndexByte(name, '_')
	if idx <= 0 || idx == len(name)-1 {
		return name
	}
	for i := idx + 1; i < len(name); i++ {
		if name[i] < '0' || name[i] > '9' {
			return name
		}
	}
	return name[:idx]
}

func findOtherDuplicateInputs(lock *flakeLockSchema, rootKey string, rootNode flakeLockNode) []DuplicateInputGroup {
	type famEntry struct {
		nodes []string
		revs  map[string]bool
		mods  []int64
	}
	families := make(map[string]*famEntry)

	// Map canonical family -> root direct input name if root directly declares one.
	rootFamInput := make(map[string]string)
	for _, direct := range sortedMapKeys(rootNode.Inputs) {
		target := resolveLockInput(lock, rootNode.Inputs[direct], 0)
		if target == "" {
			continue
		}
		if tNode, ok := lock.Nodes[target]; ok {
			fam := canonicalInputFamily(target, tNode)
			if fam != "" && rootFamInput[fam] == "" {
				rootFamInput[fam] = direct
			}
		}
	}

	nodeNames := make([]string, 0, len(lock.Nodes))
	for k := range lock.Nodes {
		if k != rootKey {
			nodeNames = append(nodeNames, k)
		}
	}
	sort.Strings(nodeNames)

	for _, name := range nodeNames {
		node := lock.Nodes[name]
		fam := canonicalInputFamily(name, node)
		if fam == "" {
			continue
		}
		fe := families[fam]
		if fe == nil {
			fe = &famEntry{revs: make(map[string]bool)}
			families[fam] = fe
		}
		fe.nodes = append(fe.nodes, name)
		fe.revs[nodeRevKey(name, node)] = true
		if node.Locked != nil && node.Locked.LastModified > 0 {
			fe.mods = append(fe.mods, node.Locked.LastModified)
		}
	}

	// Collect shortest direct-pin paths for non-nixpkgs duplicate nodes so we can emit exact `.follows` suggestions.
	nodePaths := collectDirectPinPaths(lock, rootNode)

	var out []DuplicateInputGroup
	for fam, fe := range families {
		if len(fe.nodes) < 2 {
			continue
		}
		var maxDelta float64
		if len(fe.mods) >= 2 {
			minM, maxM := fe.mods[0], fe.mods[0]
			for _, m := range fe.mods[1:] {
				if m < minM {
					minM = m
				}
				if m > maxM {
					maxM = m
				}
			}
			maxDelta = math.Round((float64(maxM-minM)/86400.0)*10) / 10
		}

		rootInput := rootFamInput[fam]
		rootTarget := ""
		if rootInput != "" {
			rootTarget = resolveLockInput(lock, rootNode.Inputs[rootInput], 0)
		}
		var suggestions []string
		if rootInput != "" {
			for _, n := range fe.nodes {
				if n == rootTarget {
					continue
				}
				for _, p := range nodePaths[n] {
					suggestions = append(suggestions, fmt.Sprintf("inputs.%s.follows = %q;", p, rootInput))
				}
			}
			sort.Strings(suggestions)
		}

		out = append(out, DuplicateInputGroup{
			Family:           fam,
			TotalNodes:       len(fe.nodes),
			DistinctRevs:     len(fe.revs),
			Nodes:            fe.nodes,
			RootInputName:    rootInput,
			MaxAgeDeltaDays:  maxDelta,
			SuggestedFollows: suggestions,
		})
	}

	// Sort by priority: well-known large families first, then TotalNodes descending, then Family name.
	sort.Slice(out, func(i, j int) bool {
		pi, pj := familyPriority(out[i].Family), familyPriority(out[j].Family)
		if pi != pj {
			return pi < pj
		}
		if out[i].TotalNodes != out[j].TotalNodes {
			return out[i].TotalNodes > out[j].TotalNodes
		}
		return out[i].Family < out[j].Family
	})
	return out
}

func familyPriority(fam string) int {
	switch fam {
	case "home-manager":
		return 0
	case "flake-parts":
		return 1
	case "flake-utils", "flake-utils-plus":
		return 2
	case "systems":
		return 3
	case "nixpkgs-lib":
		return 4
	case "flake-compat":
		return 5
	default:
		return 10
	}
}

func collectDirectPinPaths(lock *flakeLockSchema, rootNode flakeLockNode) map[string][]string {
	out := make(map[string][]string)
	seen := make(map[string]bool)

	for _, direct := range sortedMapKeys(rootNode.Inputs) {
		dKey := resolveLockInput(lock, rootNode.Inputs[direct], 0)
		if dKey == "" {
			continue
		}
		type qItem struct {
			nodeKey string
			path    []string
		}
		visited := map[string]bool{dKey: true}
		queue := []qItem{{nodeKey: dKey, path: []string{direct}}}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			curNode, ok := lock.Nodes[cur.nodeKey]
			if !ok {
				continue
			}
			for _, sub := range sortedMapKeys(curNode.Inputs) {
				raw := curNode.Inputs[sub]
				target := resolveLockInput(lock, raw, 0)
				if target == "" {
					continue
				}
				nextPath := append(append([]string(nil), cur.path...), sub)
				if !isFollowsArray(raw) {
					pStr := formatFollowsInputPath(nextPath)
					key := target + "|" + pStr
					if !seen[key] {
						seen[key] = true
						out[target] = append(out[target], pStr)
					}
				}
				if !visited[target] && len(nextPath) <= 4 {
					visited[target] = true
					queue = append(queue, qItem{nodeKey: target, path: nextPath})
				}
			}
		}
	}
	return out
}
