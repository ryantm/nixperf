package buildfix

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/closure"
	"github.com/ryantm/nixperf/internal/nixparse"
)

const (
	ScopeUser     = "user"
	ScopeOverlay  = "overlay"
	ScopeUpstream = "upstream"

	MatchMetaPosition = "meta.position"
	MatchASTIndex     = "ast-index"
	MatchOverlayAST   = "overlay-ast"
	MatchUpstream     = "upstream"

	defaultProbeTimeout = 15 * time.Second
)

// SourceLocation records the Nix source position of a derivation obtained via
// Channel 1 evaluation probing (`meta.position` or `builtins.unsafeGetAttrPos`).
type SourceLocation struct {
	DrvPath  string `json:"drv_path,omitempty"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	Col      int    `json:"col,omitempty"`
	AttrPath string `json:"attr_path,omitempty"`
	Method   string `json:"method,omitempty"` // "meta.position" or "unsafeGetAttrPos"
}

// ProbeOptions configures Channel 1 optional live Nix evaluation position probing.
type ProbeOptions struct {
	Installable  string        // Flake installable (e.g. .#default)
	File         string        // Nix file path (e.g. default.nix)
	Attr         string        // Attribute path (-A / --attr)
	Expr         string        // Optional Nix expression (-E / --expr)
	WorkDir      string        // Working directory for Nix evaluation
	ExtraNixArgs []string      // Extra flags forwarded to nix / nix-instantiate
	Impure       bool          // Pass --impure
	Timeout      time.Duration // Evaluation timeout (default 15s)
}

// AttrEntry stores parsed metadata for one attribute binding inside a derivation attrset.
type AttrEntry struct {
	Key        string           `json:"key"`
	Span       nixparse.Span    `json:"span"`
	ValueSpan  nixparse.Span    `json:"value_span"`
	Line       int              `json:"line"`
	Col        int              `json:"col"`
	StaticStr  string           `json:"static_str,omitempty"`
	StaticPath string           `json:"static_path,omitempty"`
	BoolVal    *bool            `json:"bool_val,omitempty"`
	IsInherit  bool             `json:"is_inherit,omitempty"`
	Binding    nixparse.Binding `json:"-"`
}

// ScopeInfo captures lexical scope facts at a derivation site so auto-fixes
// never capture shadowed identifiers or reference unbound names.
type ScopeInfo struct {
	TopLambda         *nixparse.LambdaExpr `json:"-"`
	TopFormals        map[string]bool      `json:"top_formals,omitempty"`
	TopHasEllipsis    bool                 `json:"top_has_ellipsis,omitempty"`
	InScope           map[string]bool      `json:"in_scope,omitempty"`
	WithNamespaces    []string             `json:"with_namespaces,omitempty"`
	Shadowed          map[string]bool      `json:"shadowed,omitempty"`
	StandardAliases   map[string]bool      `json:"standard_aliases,omitempty"`
	InnerLambdaParams map[string]bool      `json:"inner_lambda_params,omitempty"`
}

// Clone returns a deep copy of ScopeInfo's maps and slices.
func (s ScopeInfo) Clone() ScopeInfo {
	out := ScopeInfo{
		TopLambda:      s.TopLambda,
		TopHasEllipsis: s.TopHasEllipsis,
	}
	if len(s.TopFormals) > 0 {
		out.TopFormals = make(map[string]bool, len(s.TopFormals))
		for k, v := range s.TopFormals {
			out.TopFormals[k] = v
		}
	}
	if len(s.InScope) > 0 {
		out.InScope = make(map[string]bool, len(s.InScope))
		for k, v := range s.InScope {
			out.InScope[k] = v
		}
	}
	if len(s.WithNamespaces) > 0 {
		out.WithNamespaces = append([]string(nil), s.WithNamespaces...)
	}
	if len(s.Shadowed) > 0 {
		out.Shadowed = make(map[string]bool, len(s.Shadowed))
		for k, v := range s.Shadowed {
			out.Shadowed[k] = v
		}
	}
	if len(s.StandardAliases) > 0 {
		out.StandardAliases = make(map[string]bool, len(s.StandardAliases))
		for k, v := range s.StandardAliases {
			out.StandardAliases[k] = v
		}
	}
	if len(s.InnerLambdaParams) > 0 {
		out.InnerLambdaParams = make(map[string]bool, len(s.InnerLambdaParams))
		for k, v := range s.InnerLambdaParams {
			out.InnerLambdaParams[k] = v
		}
	}
	return out
}

// IndexedDrvSite describes one derivation builder invocation indexed from a local `.nix` AST.
type IndexedDrvSite struct {
	File            string               `json:"file"`
	Line            int                  `json:"line"`
	Col             int                  `json:"col"`
	Builder         string               `json:"builder"`
	BuilderBase     string               `json:"builder_base"`
	CallSpan        nixparse.Span        `json:"call_span"`
	CalleeSpan      nixparse.Span        `json:"callee_span"`
	AttrSetSpan     nixparse.Span        `json:"attr_set_span"`
	HasAttrSet      bool                 `json:"has_attr_set"`
	UsesFinalAttrs  bool                 `json:"uses_final_attrs,omitempty"`
	FinalAttrsParam string               `json:"final_attrs_param,omitempty"`
	Pname           string               `json:"pname,omitempty"`
	Name            string               `json:"name,omitempty"`
	Version         string               `json:"version,omitempty"`
	SrcPath         string               `json:"src_path,omitempty"`
	EnclosingAttr   string               `json:"enclosing_attr,omitempty"`
	FormalArgs      []string             `json:"formal_args,omitempty"`
	Attrs           map[string]AttrEntry `json:"attrs,omitempty"`
	IsOverlay       bool                 `json:"is_overlay"`
	// VersionGuardOp / VersionGuardBound record the innermost enclosing
	// `if lib.versionOlder <pkg>.version "<bound>" then ... else ...` guard
	// ("versionOlder" or "versionAtLeast"); InElseBranch is true when the site sits
	// in the else branch. Sites in a branch whose guard rejects a derivation's
	// version are never matched to it (the branch is not taken for that version).
	VersionGuardOp    string                `json:"version_guard_op,omitempty"`
	VersionGuardBound string                `json:"version_guard_bound,omitempty"`
	InElseBranch      bool                  `json:"in_else_branch,omitempty"`
	CalleeScope       ScopeInfo             `json:"-"` // Scope at builder callee (before finalAttrs: lambda)
	AttrScope         ScopeInfo             `json:"-"` // Scope inside attrset (includes finalAttrs: / rec)
	ParsedFile        *nixparse.File        `json:"-"`
	AttrSet           *nixparse.AttrSetExpr `json:"-"`
}

// WorkspaceIndex holds all derivation call sites indexed across a workspace directory.
type WorkspaceIndex struct {
	Root        string                           `json:"root"`
	Files       int                              `json:"files"`
	Sites       []*IndexedDrvSite                `json:"sites"`
	ByFile      map[string][]*IndexedDrvSite     `json:"-"`
	ByPname     map[string][]*IndexedDrvSite     `json:"-"`
	ByName      map[string][]*IndexedDrvSite     `json:"-"`
	ParseErrors map[string][]nixparse.ParseError `json:"-"`
}

// TraceOptions configures 3-channel source attribution in TraceFindings.
type TraceOptions struct {
	WorkspaceRoot string                    // Local workspace root; files outside or in /nix/store are "upstream"
	Excludes      []string                  // Optional exclude globs/names for workspace indexing
	Probe         *ProbeOptions             // Optional Channel 1 Nix eval probe (nil skips live probe)
	Positions     map[string]SourceLocation // Optional pre-probed Channel 1 positions (drvPath -> SourceLocation)
	Index         *WorkspaceIndex           // Optional pre-built Channel 2 index (reused if non-nil)
}

// TracedFinding links a closure.BuildFinding to its Nix source file and editability scope.
type TracedFinding struct {
	Finding     closure.BuildFinding `json:"finding"`
	Scope       string               `json:"scope"` // "user", "overlay", or "upstream"
	File        string               `json:"file,omitempty"`
	Line        int                  `json:"line,omitempty"`
	Col         int                  `json:"col,omitempty"`
	AttrPath    string               `json:"attr_path,omitempty"`
	MatchMethod string               `json:"match_method"` // "meta.position", "ast-index", "overlay-ast", "upstream"
	Site        *IndexedDrvSite      `json:"site,omitempty"`
}

// TraceReport summarizes 3-channel trace-back across a batch of BuildFindings.
type TraceReport struct {
	WorkspaceRoot string          `json:"workspace_root,omitempty"`
	TotalFindings int             `json:"total_findings"`
	UserCount     int             `json:"user_count"`
	OverlayCount  int             `json:"overlay_count"`
	UpstreamCount int             `json:"upstream_count"`
	ProbeWarnings []string        `json:"probe_warnings,omitempty"`
	Traced        []TracedFinding `json:"traced"`
}

// ParseMetaPosition parses a Nix `meta.position` string like "/path/to/pkg.nix:42"
// into its file path and 1-based line number.
func ParseMetaPosition(pos string) (string, int, bool) {
	pos = strings.TrimSpace(pos)
	if pos == "" {
		return "", 0, false
	}
	idx := strings.LastIndexByte(pos, ':')
	if idx <= 0 || idx == len(pos)-1 {
		return "", 0, false
	}
	line, err := strconv.Atoi(pos[idx+1:])
	if err != nil || line <= 0 {
		return "", 0, false
	}
	return pos[:idx], line, true
}

// nixProbeApplyExpr is a pure Nix function that extracts drvPath, meta.position,
// and builtins.unsafeGetAttrPos for key attributes from a derivation or a shallow
// attrset of derivations.
const nixProbeApplyExpr = `
let
  probeOne = attrPath: val:
    let
      isDrv = builtins.isAttrs val && (builtins.tryEval (val ? drvPath)).value == true;
    in
    if !isDrv then []
    else
      let
        dpRes = builtins.tryEval (builtins.unsafeDiscardStringContext val.drvPath);
        mpRes = builtins.tryEval (
          if val ? meta && builtins.isAttrs val.meta && val.meta ? position && builtins.isString val.meta.position
          then val.meta.position
          else null
        );
        pickPos = keys:
          if keys == [] then null
          else
            let
              k = builtins.head keys;
              pRes = builtins.tryEval (if val ? ${k} then builtins.unsafeGetAttrPos k val else null);
            in
            if pRes.success && pRes.value != null then pRes.value
            else pickPos (builtins.tail keys);
        apos = pickPos [ "name" "pname" "src" "buildInputs" "buildPhase" ];
      in
      if !dpRes.success || !builtins.isString dpRes.value then []
      else [{
        drvPath = dpRes.value;
        metaPos = if mpRes.success then mpRes.value else null;
        attrPos = apos;
        attrPath = attrPath;
      }];
in
x:
  let
    direct = probeOne "" x;
  in
  if direct != [] then direct
  else if builtins.isAttrs x then
    builtins.concatLists (builtins.map (k:
      let r = builtins.tryEval x.${k};
      in if r.success then probeOne k r.value else []
    ) (builtins.attrNames x))
  else []
`

type rawProbeEntry struct {
	DrvPath  string `json:"drvPath"`
	MetaPos  string `json:"metaPos"`
	AttrPath string `json:"attrPath"`
	AttrPos  *struct {
		File   string `json:"file"`
		Line   int    `json:"line"`
		Column int    `json:"column"`
	} `json:"attrPos"`
}

// ProbePositions runs Channel 1 live Nix evaluation probing to map drvPath -> SourceLocation
// using `meta.position` and `builtins.unsafeGetAttrPos`.
// When opts has no Installable, File, or Expr, it returns an empty map and nil error.
func ProbePositions(ctx context.Context, opts ProbeOptions) (map[string]SourceLocation, error) {
	if opts.Installable == "" && opts.File == "" && opts.Expr == "" {
		return map[string]SourceLocation{}, nil
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultProbeTimeout
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	var cmd *exec.Cmd
	if opts.Installable != "" {
		nixBin, err := exec.LookPath("nix")
		if err != nil {
			return nil, fmt.Errorf("probe positions: nix binary not found: %w", err)
		}
		args := []string{"eval", "--json", opts.Installable, "--apply", nixProbeApplyExpr}
		if opts.Impure {
			args = append(args, "--impure")
		}
		args = append(args, opts.ExtraNixArgs...)
		cmd = exec.CommandContext(ctx, nixBin, args...)
	} else {
		targetExpr, err := buildProbeTargetExpr(opts)
		if err != nil {
			return nil, err
		}
		fullExpr := fmt.Sprintf("(%s) (%s)", nixProbeApplyExpr, targetExpr)
		if instBin, err := exec.LookPath("nix-instantiate"); err == nil {
			args := []string{"--eval", "--strict", "--json", "-E", fullExpr}
			args = append(args, opts.ExtraNixArgs...)
			cmd = exec.CommandContext(ctx, instBin, args...)
		} else if nixBin, err2 := exec.LookPath("nix"); err2 == nil {
			args := []string{"eval", "--json", "--expr", fullExpr}
			if opts.Impure {
				args = append(args, "--impure")
			}
			args = append(args, opts.ExtraNixArgs...)
			cmd = exec.CommandContext(ctx, nixBin, args...)
		} else {
			return nil, fmt.Errorf("probe positions: neither nix-instantiate nor nix found in PATH")
		}
	}

	if opts.WorkDir != "" {
		cmd.Dir = opts.WorkDir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("probe positions failed: %w: %s", err, msg)
		}
		return nil, fmt.Errorf("probe positions failed: %w", err)
	}

	return parseProbeJSON(stdout.Bytes())
}

func buildProbeTargetExpr(opts ProbeOptions) (string, error) {
	if opts.Expr != "" {
		if opts.Attr != "" {
			return fmt.Sprintf("(%s).%s", opts.Expr, opts.Attr), nil
		}
		return opts.Expr, nil
	}
	filePath := opts.File
	if !filepath.IsAbs(filePath) && opts.WorkDir != "" {
		filePath = filepath.Join(opts.WorkDir, filePath)
	}
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return "", fmt.Errorf("resolve probe file %q: %w", opts.File, err)
	}
	escaped := strings.ReplaceAll(absPath, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	base := fmt.Sprintf(`let __f = import "%s"; __v = if builtins.isFunction __f then __f {} else __f; in __v`, escaped)
	if opts.Attr != "" {
		return fmt.Sprintf("(%s).%s", base, opts.Attr), nil
	}
	return base, nil
}

func parseProbeJSON(raw []byte) (map[string]SourceLocation, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return map[string]SourceLocation{}, nil
	}
	var entries []rawProbeEntry
	if err := json.Unmarshal(trimmed, &entries); err != nil {
		return nil, fmt.Errorf("decode probe json: %w", err)
	}
	out := make(map[string]SourceLocation, len(entries))
	for _, ent := range entries {
		dp := closure.StripDrvOutputSuffix(ent.DrvPath)
		if dp == "" {
			continue
		}
		var metaLoc, attrLoc SourceLocation
		hasMeta := false
		hasAttr := false
		if f, ln, ok := ParseMetaPosition(ent.MetaPos); ok {
			metaLoc = SourceLocation{
				DrvPath:  dp,
				File:     f,
				Line:     ln,
				AttrPath: ent.AttrPath,
				Method:   MatchMetaPosition,
			}
			hasMeta = true
		}
		if ent.AttrPos != nil && ent.AttrPos.File != "" && ent.AttrPos.Line > 0 {
			attrLoc = SourceLocation{
				DrvPath:  dp,
				File:     ent.AttrPos.File,
				Line:     ent.AttrPos.Line,
				Col:      ent.AttrPos.Column,
				AttrPath: ent.AttrPath,
				Method:   "unsafeGetAttrPos",
			}
			hasAttr = true
		}
		switch {
		case hasMeta && hasAttr:
			// If meta.position points into /nix/store (e.g., overridden nixpkgs drv)
			// while unsafeGetAttrPos points to a local non-store file, prefer the local file.
			if isNixStorePath(metaLoc.File) && !isNixStorePath(attrLoc.File) {
				out[dp] = attrLoc
			} else {
				out[dp] = metaLoc
			}
		case hasMeta:
			out[dp] = metaLoc
		case hasAttr:
			out[dp] = attrLoc
		}
	}
	return out, nil
}

// defaultSkipDirs are directories skipped when indexing a workspace for `.nix` files.
var defaultSkipDirs = map[string]bool{
	".git":         true,
	".hg":          true,
	".svn":         true,
	".direnv":      true,
	"node_modules": true,
	"target":       true,
	"vendor":       true,
	"result":       true,
}

// IndexWorkspace walks local `.nix` files under root using `nixparse.ParseBytes` and indexes
// every derivation builder call along with its attrset, formal parameters, lexical scope, and overlay status.
func IndexWorkspace(root string, excludes []string) (*WorkspaceIndex, error) {
	if root == "" {
		return nil, fmt.Errorf("workspace root must not be empty")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace root %q: %w", root, err)
	}
	if resolved, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = resolved
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		return nil, fmt.Errorf("stat workspace root %q: %w", absRoot, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("workspace root %q is not a directory", absRoot)
	}

	idx := &WorkspaceIndex{
		Root:        absRoot,
		ByFile:      make(map[string][]*IndexedDrvSite),
		ByPname:     make(map[string][]*IndexedDrvSite),
		ByName:      make(map[string][]*IndexedDrvSite),
		ParseErrors: make(map[string][]nixparse.ParseError),
	}

	err = filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		rel, _ := filepath.Rel(absRoot, path)
		relSlash := filepath.ToSlash(rel)
		name := d.Name()

		if d.IsDir() {
			if path != absRoot {
				if defaultSkipDirs[name] || strings.HasPrefix(name, "result-") {
					return filepath.SkipDir
				}
				if matchesExclude(relSlash, name, excludes) {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			// Avoid following symlinks into /nix/store or outside workspace.
			return nil
		}
		if !strings.HasSuffix(name, ".nix") {
			return nil
		}
		if matchesExclude(relSlash, name, excludes) {
			return nil
		}

		src, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		idx.Files++
		sites, parseErrs := IndexFile(path, src)
		if len(parseErrs) > 0 {
			idx.ParseErrors[path] = parseErrs
		}
		for _, s := range sites {
			idx.addSite(s)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	sortSites(idx.Sites)
	for _, list := range idx.ByFile {
		sortSites(list)
	}
	for _, list := range idx.ByPname {
		sortSites(list)
	}
	for _, list := range idx.ByName {
		sortSites(list)
	}
	return idx, nil
}

func (idx *WorkspaceIndex) addSite(s *IndexedDrvSite) {
	idx.Sites = append(idx.Sites, s)
	idx.ByFile[s.File] = append(idx.ByFile[s.File], s)
	if s.Pname != "" {
		idx.ByPname[s.Pname] = append(idx.ByPname[s.Pname], s)
	}
	if s.Name != "" {
		idx.ByName[s.Name] = append(idx.ByName[s.Name], s)
	}
}

func sortSites(sites []*IndexedDrvSite) {
	sort.Slice(sites, func(i, j int) bool {
		if sites[i].File != sites[j].File {
			return sites[i].File < sites[j].File
		}
		if sites[i].Line != sites[j].Line {
			return sites[i].Line < sites[j].Line
		}
		return sites[i].Col < sites[j].Col
	})
}

func matchesExclude(relSlash, baseName string, excludes []string) bool {
	for _, pat := range excludes {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		pat = filepath.ToSlash(pat)
		if pat == baseName || pat == relSlash {
			return true
		}
		if strings.HasPrefix(relSlash, strings.TrimSuffix(pat, "/")+"/") {
			return true
		}
		if ok, _ := filepath.Match(pat, baseName); ok {
			return true
		}
		if ok, _ := filepath.Match(pat, relSlash); ok {
			return true
		}
	}
	return false
}

// IndexFile parses a single Nix file buffer and returns all indexed derivation sites
// along with any parse errors.
func IndexFile(path string, src []byte) ([]*IndexedDrvSite, []nixparse.ParseError) {
	f := nixparse.ParseBytes(path, src)
	if f.Root == nil {
		return nil, f.Errors
	}
	ix := &fileIndexer{
		file:        f,
		visitedApps: make(map[*nixparse.AppExpr]bool),
		letStrings:  []map[string]string{{}},
	}
	// Check top-level formal lambda `{ stdenv, lib, ... }: ...`
	if lam, ok := nixparse.UnwrapParen(f.Root).(*nixparse.LambdaExpr); ok && lam.HasFormals {
		ix.topLambda = lam
		ix.topFormals = make(map[string]bool, len(lam.Formals))
		for _, fm := range lam.Formals {
			ix.topFormals[fm.Name] = true
			ix.formalArgs = append(ix.formalArgs, fm.Name)
		}
		sort.Strings(ix.formalArgs)
	}
	ix.walk(f.Root, "", false)
	sortSites(ix.sites)
	return ix.sites, f.Errors
}

type lexFrame struct {
	kind            string // "formal", "lambda", "let", "rec", "with"
	bindings        map[string]bool
	standardAliases map[string]bool
	shadowed        map[string]bool
	withNS          string
	isTopLambda     bool
}

type fileIndexer struct {
	file        *nixparse.File
	topLambda   *nixparse.LambdaExpr
	topFormals  map[string]bool
	formalArgs  []string
	frames      []lexFrame
	letStrings  []map[string]string
	visitedApps map[*nixparse.AppExpr]bool
	sites       []*IndexedDrvSite
	guards      []versionGuard
}

// versionGuard is a parsed `lib.versionOlder <subject>.version "<bound>"` /
// `lib.versionAtLeast ...` if-condition and the branch currently being walked.
type versionGuard struct {
	op      string // "versionOlder" or "versionAtLeast"
	bound   string
	subject string // attr leaf owning `.version` (e.g. "quickshell"), "" if unknown
	inElse  bool
}

// parseVersionGuard recognises `[lib.|lib.strings.|builtins-free] versionOlder X.version "B"`
// and `versionAtLeast X.version "B"` (optionally negated with `!`). It returns
// false for any other condition.
func parseVersionGuard(cond nixparse.Expr) (versionGuard, bool) {
	negated := false
	cur := nixparse.UnwrapParen(cond)
	for {
		u, ok := cur.(*nixparse.UnaryExpr)
		if !ok || u.Op != nixparse.TokNot {
			break
		}
		negated = !negated
		cur = nixparse.UnwrapParen(u.Expr)
	}
	fn, args := nixparse.FlattenApp(cur)
	if len(args) != 2 {
		return versionGuard{}, false
	}
	callee, ok := nixparse.StaticCallPath(fn)
	if !ok {
		return versionGuard{}, false
	}
	op := callee
	if dot := strings.LastIndexByte(callee, '.'); dot >= 0 {
		op = callee[dot+1:]
		prefix := callee[:dot]
		if prefix != "lib" && prefix != "lib.strings" && !strings.HasSuffix(prefix, ".lib") && !strings.HasSuffix(prefix, ".lib.strings") {
			return versionGuard{}, false
		}
	}
	if op != "versionOlder" && op != "versionAtLeast" {
		return versionGuard{}, false
	}
	bound, ok := nixparse.StaticString(args[1])
	if !ok || bound == "" {
		return versionGuard{}, false
	}
	subject := ""
	if p, ok := nixparse.StaticCallPath(args[0]); ok && strings.HasSuffix(p, ".version") {
		parts := strings.Split(strings.TrimSuffix(p, ".version"), ".")
		subject = parts[len(parts)-1]
	}
	if negated {
		// !versionOlder v b == versionAtLeast v b, and vice versa.
		if op == "versionOlder" {
			op = "versionAtLeast"
		} else {
			op = "versionOlder"
		}
	}
	return versionGuard{op: op, bound: bound, subject: subject}, true
}

// versionGuardSatisfied reports whether a derivation with `version` would take the
// branch a site sits in. Sites without a guard (or an unknown version) always match.
func versionGuardSatisfied(s *IndexedDrvSite, version string) bool {
	if s == nil || s.VersionGuardOp == "" || s.VersionGuardBound == "" || version == "" {
		return true
	}
	cmp := compareNixVersions(version, s.VersionGuardBound)
	var thenTaken bool
	switch s.VersionGuardOp {
	case "versionOlder":
		thenTaken = cmp < 0
	case "versionAtLeast":
		thenTaken = cmp >= 0
	default:
		return true
	}
	return thenTaken != s.InElseBranch
}

// compareNixVersions implements Nix's `builtins.compareVersions`: versions are split
// into components at '.'/'-' separators and digit/non-digit boundaries; numeric
// components compare numerically, "" sorts before numbers, "pre" sorts before
// everything else, and a number sorts after a non-numeric string (2.3a < 2.3.1).
// It returns -1, 0 or 1.
func compareNixVersions(v1, v2 string) int {
	p1, p2 := 0, 0
	for p1 < len(v1) || p2 < len(v2) {
		var c1, c2 string
		c1, p1 = nextVersionComponent(v1, p1)
		c2, p2 = nextVersionComponent(v2, p2)
		if versionComponentLess(c1, c2) {
			return -1
		}
		if versionComponentLess(c2, c1) {
			return 1
		}
	}
	return 0
}

func nextVersionComponent(s string, p int) (string, int) {
	for p < len(s) && (s[p] == '.' || s[p] == '-') {
		p++
	}
	if p >= len(s) {
		return "", p
	}
	start := p
	if isASCIIDigit(s[p]) {
		for p < len(s) && isASCIIDigit(s[p]) {
			p++
		}
	} else {
		for p < len(s) && !isASCIIDigit(s[p]) && s[p] != '.' && s[p] != '-' {
			p++
		}
	}
	return s[start:p], p
}

func isASCIIDigit(b byte) bool { return b >= '0' && b <= '9' }

func versionComponentLess(c1, c2 string) bool {
	// Nix parses components with string2Int<int>: out-of-range numbers are non-numeric.
	n1, err1 := strconv.ParseInt(c1, 10, 32)
	n2, err2 := strconv.ParseInt(c2, 10, 32)
	num1, num2 := err1 == nil, err2 == nil
	switch {
	case num1 && num2:
		return n1 < n2
	case c1 == "" && num2:
		return true
	case c1 == "pre" && c2 != "pre":
		return true
	case c2 == "pre":
		return false
	case num2:
		return true
	case num1:
		return false
	default:
		return c1 < c2
	}
}

func (ix *fileIndexer) pushStrings(m map[string]string) {
	ix.letStrings = append(ix.letStrings, m)
}

func (ix *fileIndexer) popStrings() {
	if len(ix.letStrings) > 1 {
		ix.letStrings = ix.letStrings[:len(ix.letStrings)-1]
	}
}

func (ix *fileIndexer) lookupStaticString(name string) (string, bool) {
	for i := len(ix.letStrings) - 1; i >= 0; i-- {
		if v, ok := ix.letStrings[i][name]; ok {
			return v, true
		}
	}
	return "", false
}

func (ix *fileIndexer) snapshotScope() ScopeInfo {
	sc := ScopeInfo{
		TopLambda:         ix.topLambda,
		InScope:           make(map[string]bool),
		Shadowed:          make(map[string]bool),
		StandardAliases:   make(map[string]bool),
		InnerLambdaParams: make(map[string]bool),
	}
	if ix.topLambda != nil {
		sc.TopHasEllipsis = ix.topLambda.HasEllipsis
		sc.TopFormals = make(map[string]bool, len(ix.topFormals))
		for k, v := range ix.topFormals {
			sc.TopFormals[k] = v
		}
	}
	for _, fr := range ix.frames {
		if fr.kind == "with" && fr.withNS != "" {
			sc.WithNamespaces = append(sc.WithNamespaces, fr.withNS)
			continue
		}
		for k := range fr.bindings {
			sc.InScope[k] = true
			if fr.kind == "lambda" && !fr.isTopLambda {
				sc.InnerLambdaParams[k] = true
			}
		}
		for k := range fr.standardAliases {
			sc.StandardAliases[k] = true
			sc.InScope[k] = true
			// A standard alias in an inner scope restores standard meaning.
			delete(sc.Shadowed, k)
		}
		for k := range fr.shadowed {
			sc.Shadowed[k] = true
		}
	}
	return sc
}

func isPkgsNamespace(ns string) bool {
	switch ns {
	case "pkgs", "nixpkgs", "final", "prev", "super", "self", "pkgsStatic", "pkgsCross":
		return true
	}
	return strings.HasSuffix(ns, ".pkgs") || strings.HasSuffix(ns, ".nixpkgs")
}

func isStandardLibAliasRHS(rhs string) bool {
	return rhs == "lib" || rhs == "pkgs.lib" || rhs == "nixpkgs.lib" ||
		rhs == "final.lib" || rhs == "prev.lib" || strings.HasSuffix(rhs, ".lib")
}

func isStandardPkgAliasRHS(name, rhs string) bool {
	if rhs == name {
		return true
	}
	dot := strings.LastIndexByte(rhs, '.')
	if dot <= 0 {
		return false
	}
	prefix := rhs[:dot]
	leaf := rhs[dot+1:]
	return leaf == name && isPkgsNamespace(prefix)
}

func (ix *fileIndexer) buildBindingsFrame(kind string, bindings []nixparse.Binding) (lexFrame, map[string]string) {
	fr := lexFrame{
		kind:            kind,
		bindings:        make(map[string]bool),
		standardAliases: make(map[string]bool),
		shadowed:        make(map[string]bool),
	}
	strMap := make(map[string]string)
	for _, b := range bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			if len(nb.Path) == 0 || nb.Path[0].IsDynamic || nb.Path[0].Static == "" {
				continue
			}
			key := nb.Path[0].Static
			fr.bindings[key] = true
			if len(nb.Path) == 1 {
				if s, ok := nixparse.StaticString(nb.Value); ok {
					strMap[key] = s
				}
				if rhsPath, ok := nixparse.StaticCallPath(nb.Value); ok {
					if key == "lib" && isStandardLibAliasRHS(rhsPath) {
						fr.standardAliases[key] = true
					} else if isStandardPkgAliasRHS(key, rhsPath) {
						fr.standardAliases[key] = true
					} else {
						fr.shadowed[key] = true
					}
				} else {
					fr.shadowed[key] = true
				}
			} else {
				// Dotted binding (`let lib.foo = 1;`) makes `key` a fresh attrset,
				// shadowing any outer binding of the same name.
				fr.shadowed[key] = true
			}
		case *nixparse.InheritBinding:
			var fromPath string
			hasFrom := false
			if nb.From != nil {
				fromPath, hasFrom = nixparse.StaticCallPath(nb.From)
			}
			for _, seg := range nb.Attrs {
				if seg.IsDynamic || seg.Static == "" {
					continue
				}
				key := seg.Static
				fr.bindings[key] = true
				if nb.From == nil {
					// Bare `inherit x;` keeps outer binding without shadowing.
					if v, ok := ix.lookupStaticString(key); ok {
						strMap[key] = v
					}
					continue
				}
				if hasFrom && (isPkgsNamespace(fromPath) || (key == "lib" && isStandardLibAliasRHS(fromPath+".lib"))) {
					fr.standardAliases[key] = true
				} else {
					fr.shadowed[key] = true
				}
			}
		}
	}
	return fr, strMap
}

func (ix *fileIndexer) walk(e nixparse.Expr, enclosingAttr string, inOverlay bool) {
	if e == nil {
		return
	}
	switch n := e.(type) {
	case *nixparse.ParenExpr:
		ix.walk(n.Expr, enclosingAttr, inOverlay)

	case *nixparse.LambdaExpr:
		isTop := n == ix.topLambda
		fr := lexFrame{
			kind:        "lambda",
			bindings:    make(map[string]bool),
			shadowed:    make(map[string]bool),
			isTopLambda: isTop,
		}
		if n.HasFormals {
			fr.kind = "formal"
			for _, fm := range n.Formals {
				fr.bindings[fm.Name] = true
				if !isTop {
					fr.shadowed[fm.Name] = true
				}
			}
		}
		if n.Param != "" {
			fr.bindings[n.Param] = true
			if !isTop {
				fr.shadowed[n.Param] = true
			}
		}
		// Detect overlay lambda pattern: `final: prev: ...` or `self: super: ...`
		childOverlay := inOverlay
		if !n.HasFormals && isOverlayOuterParam(n.Param) {
			if inner, ok := nixparse.UnwrapParen(n.Body).(*nixparse.LambdaExpr); ok && !inner.HasFormals && isOverlayInnerParam(inner.Param) {
				childOverlay = true
			}
		}
		for _, fm := range n.Formals {
			if fm.Default != nil {
				ix.walk(fm.Default, "", inOverlay)
			}
		}
		ix.frames = append(ix.frames, fr)
		ix.walk(n.Body, enclosingAttr, childOverlay)
		ix.frames = ix.frames[:len(ix.frames)-1]

	case *nixparse.LetExpr:
		fr, strMap := ix.buildBindingsFrame("let", n.Bindings)
		ix.frames = append(ix.frames, fr)
		ix.pushStrings(strMap)
		for _, b := range n.Bindings {
			ix.walkBinding(b, inOverlay)
		}
		ix.walk(n.Body, enclosingAttr, inOverlay)
		ix.popStrings()
		ix.frames = ix.frames[:len(ix.frames)-1]

	case *nixparse.WithExpr:
		ix.walk(n.Namespace, "", inOverlay)
		ns, _ := nixparse.StaticCallPath(n.Namespace)
		fr := lexFrame{kind: "with", withNS: ns}
		ix.frames = append(ix.frames, fr)
		ix.walk(n.Body, enclosingAttr, inOverlay)
		ix.frames = ix.frames[:len(ix.frames)-1]

	case *nixparse.AttrSetExpr:
		pushed := false
		if n.Rec || n.Legacy {
			fr, strMap := ix.buildBindingsFrame("rec", n.Bindings)
			ix.frames = append(ix.frames, fr)
			ix.pushStrings(strMap)
			pushed = true
		}
		for _, b := range n.Bindings {
			ix.walkBinding(b, inOverlay)
		}
		if pushed {
			ix.popStrings()
			ix.frames = ix.frames[:len(ix.frames)-1]
		}

	case *nixparse.AppExpr:
		if !ix.visitedApps[n] {
			// Mark all inner AppExpr nodes in this flattened call chain so we only
			// evaluate the call once at its outermost application.
			cur := nixparse.UnwrapParen(n)
			for {
				a, ok := cur.(*nixparse.AppExpr)
				if !ok {
					break
				}
				ix.visitedApps[a] = true
				cur = nixparse.UnwrapParen(a.Fn)
			}
			ix.inspectApp(n, enclosingAttr, inOverlay)
		}
		// Still recurse into Fn and Arg to find nested derivations (e.g., inside passthru or overrideAttrs target).
		ix.walk(n.Fn, "", inOverlay)
		ix.walk(n.Arg, "", inOverlay)

	case *nixparse.ListExpr:
		for _, el := range n.Elems {
			ix.walk(el, "", inOverlay)
		}

	case *nixparse.IfExpr:
		ix.walk(n.Cond, "", inOverlay)
		if g, ok := parseVersionGuard(n.Cond); ok {
			ix.guards = append(ix.guards, g)
			ix.walk(n.Then, enclosingAttr, inOverlay)
			ix.guards[len(ix.guards)-1].inElse = true
			ix.walk(n.Else, enclosingAttr, inOverlay)
			ix.guards = ix.guards[:len(ix.guards)-1]
		} else {
			ix.walk(n.Then, enclosingAttr, inOverlay)
			ix.walk(n.Else, enclosingAttr, inOverlay)
		}

	case *nixparse.AssertExpr:
		ix.walk(n.Cond, "", inOverlay)
		ix.walk(n.Body, enclosingAttr, inOverlay)

	case *nixparse.SelectExpr:
		ix.walk(n.Target, "", inOverlay)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				ix.walk(seg.Dynamic, "", inOverlay)
			}
		}
		if n.Default != nil {
			ix.walk(n.Default, "", inOverlay)
		}

	case *nixparse.HasAttrExpr:
		ix.walk(n.Target, "", inOverlay)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				ix.walk(seg.Dynamic, "", inOverlay)
			}
		}

	case *nixparse.UnaryExpr:
		ix.walk(n.Expr, "", inOverlay)

	case *nixparse.BinaryExpr:
		ix.walk(n.Left, "", inOverlay)
		ix.walk(n.Right, "", inOverlay)

	case *nixparse.StringExpr:
		for _, p := range n.Parts {
			if p.IsExpr {
				ix.walk(p.Expr, "", inOverlay)
			}
		}

	case *nixparse.PathExpr:
		for _, p := range n.Parts {
			if p.IsExpr {
				ix.walk(p.Expr, "", inOverlay)
			}
		}
	}
}

func (ix *fileIndexer) walkBinding(b nixparse.Binding, inOverlay bool) {
	switch nb := b.(type) {
	case *nixparse.AttrBinding:
		attrName := ""
		if len(nb.Path) > 0 && !nb.Path[len(nb.Path)-1].IsDynamic {
			attrName = nb.Path[len(nb.Path)-1].Static
		}
		childOverlay := inOverlay
		if len(nb.Path) > 0 && !nb.Path[0].IsDynamic && (nb.Path[0].Static == "overlays" || nb.Path[0].Static == "overlay") {
			childOverlay = true
		}
		for _, seg := range nb.Path {
			if seg.IsDynamic {
				ix.walk(seg.Dynamic, "", inOverlay)
			}
		}
		ix.walk(nb.Value, attrName, childOverlay)
	case *nixparse.InheritBinding:
		if nb.From != nil {
			ix.walk(nb.From, "", inOverlay)
		}
		for _, seg := range nb.Attrs {
			if seg.IsDynamic {
				ix.walk(seg.Dynamic, "", inOverlay)
			}
		}
	}
}

func isOverlayOuterParam(name string) bool {
	switch name {
	case "final", "self", "f":
		return true
	}
	return false
}

func isOverlayInnerParam(name string) bool {
	switch name {
	case "prev", "super", "previous", "p":
		return true
	}
	return false
}

func builderBaseName(callee string) (string, bool) {
	if callee == "" {
		return "", false
	}
	base := callee
	if dot := strings.LastIndexByte(callee, '.'); dot >= 0 {
		base = callee[dot+1:]
	}
	switch base {
	case "mkDerivation",
		"buildGoModule",
		"buildRustPackage",
		"buildPythonPackage",
		"buildPythonApplication",
		"runCommand",
		"runCommandCC",
		"runCommandLocal",
		"runCommandNoCC",
		"writeShellApplication",
		"writeText",
		"writeTextFile",
		"writeShellScript",
		"writeShellScriptBin",
		"overrideAttrs",
		"override",
		"derivation":
		return base, true
	default:
		return "", false
	}
}

func (ix *fileIndexer) inspectApp(app *nixparse.AppExpr, enclosingAttr string, inOverlay bool) {
	fn, args := nixparse.FlattenApp(app)
	callee, ok := nixparse.StaticCallPath(fn)
	if !ok {
		// Handle dynamic target `.overrideAttrs` / `.override`, e.g. `(pkgs.foo.override { ... }).overrideAttrs { ... }`
		if sel, isSel := nixparse.UnwrapParen(fn).(*nixparse.SelectExpr); isSel && len(sel.Path) > 0 && !sel.Path[len(sel.Path)-1].IsDynamic {
			leaf := sel.Path[len(sel.Path)-1].Static
			if leaf == "overrideAttrs" || leaf == "override" {
				callee = leaf
				ok = true
			}
		}
	}
	if !ok {
		return
	}
	base, recognized := builderBaseName(callee)
	if !recognized || len(args) == 0 {
		return
	}

	pos := ix.file.Lines.LineCol(app.Span.Start)
	calleeScope := ix.snapshotScope()
	isOverlay := inOverlay || base == "overrideAttrs" || base == "override"

	site := &IndexedDrvSite{
		File:          ix.file.Path,
		Line:          pos.Line,
		Col:           pos.Col,
		Builder:       callee,
		BuilderBase:   base,
		CallSpan:      app.Span,
		CalleeSpan:    fn.GetSpan(),
		EnclosingAttr: enclosingAttr,
		FormalArgs:    append([]string(nil), ix.formalArgs...),
		Attrs:         make(map[string]AttrEntry),
		IsOverlay:     isOverlay,
		CalleeScope:   calleeScope,
		AttrScope:     calleeScope.Clone(),
		ParsedFile:    ix.file,
	}

	// Infer package name from `<target>.overrideAttrs` / `<target>.override` if present (e.g. `prev.hello.overrideAttrs`).
	if (base == "overrideAttrs" || base == "override") && strings.Contains(callee, ".") {
		parts := strings.Split(callee, ".")
		if len(parts) >= 2 {
			targetLeaf := parts[len(parts)-2]
			if targetLeaf != "" && targetLeaf != "pkgs" && targetLeaf != "prev" && targetLeaf != "super" && targetLeaf != "final" {
				if site.EnclosingAttr == "" {
					site.EnclosingAttr = targetLeaf
				}
				site.Pname = targetLeaf
			}
		}
	}

	var attrSet *nixparse.AttrSetExpr
	var extraParams []string
	var extraLetBindings []nixparse.Binding

	switch base {
	case "runCommand", "runCommandCC", "runCommandLocal", "runCommandNoCC":
		if name, ok := ix.evalStaticString(args[0], nil); ok {
			site.Name = name
		}
		if len(args) >= 2 {
			attrSet, extraParams, extraLetBindings = extractAttrSetFromArg(args[1])
		}
	case "writeText", "writeShellScript", "writeShellScriptBin":
		if name, ok := ix.evalStaticString(args[0], nil); ok {
			site.Name = name
		}
	default:
		attrSet, extraParams, extraLetBindings = extractAttrSetFromArg(args[0])
	}

	if attrSet != nil {
		site.HasAttrSet = true
		site.AttrSetSpan = attrSet.Span
		site.AttrSet = attrSet
		if len(extraParams) > 0 {
			site.UsesFinalAttrs = true
			site.FinalAttrsParam = extraParams[0]
		}
		// Update AttrScope with any inner lambda params (e.g. finalAttrs:), inner let bindings, or rec bindings.
		attrScope := calleeScope.Clone()
		for _, p := range extraParams {
			if attrScope.InScope == nil {
				attrScope.InScope = make(map[string]bool)
			}
			if attrScope.Shadowed == nil {
				attrScope.Shadowed = make(map[string]bool)
			}
			if attrScope.InnerLambdaParams == nil {
				attrScope.InnerLambdaParams = make(map[string]bool)
			}
			attrScope.InScope[p] = true
			attrScope.Shadowed[p] = true
			attrScope.InnerLambdaParams[p] = true
		}
		var localStrs map[string]string
		if len(extraLetBindings) > 0 {
			fr, sm := ix.buildBindingsFrame("let", extraLetBindings)
			applyFrameToScope(&attrScope, fr)
			localStrs = sm
		}
		if attrSet.Rec || attrSet.Legacy {
			fr, sm := ix.buildBindingsFrame("rec", attrSet.Bindings)
			applyFrameToScope(&attrScope, fr)
			if localStrs == nil {
				localStrs = sm
			} else {
				for k, v := range sm {
					localStrs[k] = v
				}
			}
		}
		site.AttrScope = attrScope

		// First pass over attrset bindings to collect static strings (pname, version) for interpolation resolution.
		attrStrs := make(map[string]string)
		for k, v := range localStrs {
			attrStrs[k] = v
		}
		for _, b := range attrSet.Bindings {
			if ab, ok := b.(*nixparse.AttrBinding); ok && len(ab.Path) == 1 && !ab.Path[0].IsDynamic {
				if s, ok := ix.evalStaticString(ab.Value, attrStrs); ok {
					attrStrs[ab.Path[0].Static] = s
				}
			} else if ib, ok := b.(*nixparse.InheritBinding); ok && ib.From == nil {
				for _, seg := range ib.Attrs {
					if !seg.IsDynamic && seg.Static != "" {
						if s, ok := ix.lookupStaticString(seg.Static); ok {
							attrStrs[seg.Static] = s
						}
					}
				}
			}
		}

		// Second pass to populate site.Attrs and pname/name/version/src.
		for _, b := range attrSet.Bindings {
			switch nb := b.(type) {
			case *nixparse.AttrBinding:
				if len(nb.Path) != 1 || nb.Path[0].IsDynamic || nb.Path[0].Static == "" {
					continue
				}
				key := nb.Path[0].Static
				bp := ix.file.Lines.LineCol(nb.Span.Start)
				ent := AttrEntry{
					Key:       key,
					Span:      nb.Span,
					ValueSpan: nb.Value.GetSpan(),
					Line:      bp.Line,
					Col:       bp.Col,
					Binding:   nb,
				}
				if s, ok := ix.evalStaticString(nb.Value, attrStrs); ok {
					ent.StaticStr = s
				}
				if pe, ok := nixparse.UnwrapParen(nb.Value).(*nixparse.PathExpr); ok {
					if sp, ok := pe.StaticPath(); ok {
						ent.StaticPath = sp
					}
				}
				if id, ok := nixparse.UnwrapParen(nb.Value).(*nixparse.Ident); ok {
					if id.Name == "true" {
						v := true
						ent.BoolVal = &v
					} else if id.Name == "false" {
						v := false
						ent.BoolVal = &v
					}
				}
				site.Attrs[key] = ent
				switch key {
				case "pname":
					if ent.StaticStr != "" {
						site.Pname = ent.StaticStr
					}
				case "name":
					if ent.StaticStr != "" {
						site.Name = ent.StaticStr
					}
				case "version":
					if ent.StaticStr != "" {
						site.Version = ent.StaticStr
					}
				case "src":
					if ent.StaticPath != "" {
						site.SrcPath = ent.StaticPath
					}
				}
			case *nixparse.InheritBinding:
				bp := ix.file.Lines.LineCol(nb.Span.Start)
				for _, seg := range nb.Attrs {
					if seg.IsDynamic || seg.Static == "" {
						continue
					}
					key := seg.Static
					ent := AttrEntry{
						Key:       key,
						Span:      nb.Span,
						ValueSpan: seg.Span,
						Line:      bp.Line,
						Col:       bp.Col,
						IsInherit: true,
						Binding:   nb,
					}
					if nb.From == nil {
						if s, ok := ix.lookupStaticString(key); ok {
							ent.StaticStr = s
						}
					}
					site.Attrs[key] = ent
					switch key {
					case "pname":
						if ent.StaticStr != "" {
							site.Pname = ent.StaticStr
						}
					case "name":
						if ent.StaticStr != "" {
							site.Name = ent.StaticStr
						}
					case "version":
						if ent.StaticStr != "" {
							site.Version = ent.StaticStr
						}
					}
				}
			}
		}

		// Compose Name from pname + version when Name wasn't explicitly set.
		if site.Name == "" && site.Pname != "" && site.Version != "" {
			site.Name = site.Pname + "-" + site.Version
		}
	}

	ix.attachVersionGuard(site)
	ix.sites = append(ix.sites, site)
}

// attachVersionGuard records the innermost enclosing version guard whose subject
// plausibly refers to this site's package (same attr leaf as the site's pname or
// enclosing attr, or an unknown subject/site name).
func (ix *fileIndexer) attachVersionGuard(site *IndexedDrvSite) {
	for i := len(ix.guards) - 1; i >= 0; i-- {
		g := ix.guards[i]
		if g.subject != "" {
			name := site.Pname
			if name == "" {
				name = site.EnclosingAttr
			}
			if name != "" && name != g.subject {
				continue
			}
		}
		site.VersionGuardOp = g.op
		site.VersionGuardBound = g.bound
		site.InElseBranch = g.inElse
		return
	}
}

func applyFrameToScope(sc *ScopeInfo, fr lexFrame) {
	if sc.InScope == nil {
		sc.InScope = make(map[string]bool)
	}
	if sc.StandardAliases == nil {
		sc.StandardAliases = make(map[string]bool)
	}
	if sc.Shadowed == nil {
		sc.Shadowed = make(map[string]bool)
	}
	for k := range fr.bindings {
		sc.InScope[k] = true
	}
	for k := range fr.standardAliases {
		sc.StandardAliases[k] = true
		sc.InScope[k] = true
		delete(sc.Shadowed, k)
	}
	for k := range fr.shadowed {
		sc.Shadowed[k] = true
	}
}

// extractAttrSetFromArg unwraps `{ ... }`, `finalAttrs: { ... }`, `final: prev: { ... }`,
// and `finalAttrs: let ... in { ... }`.
func extractAttrSetFromArg(arg nixparse.Expr) (*nixparse.AttrSetExpr, []string, []nixparse.Binding) {
	cur := nixparse.UnwrapParen(arg)
	var params []string
	var letBindings []nixparse.Binding

	for i := 0; i < 4; i++ {
		switch n := cur.(type) {
		case *nixparse.AttrSetExpr:
			return n, params, letBindings
		case *nixparse.LambdaExpr:
			if n.HasFormals {
				return nil, nil, nil
			}
			if n.Param != "" {
				params = append(params, n.Param)
			}
			cur = nixparse.UnwrapParen(n.Body)
		case *nixparse.LetExpr:
			letBindings = append(letBindings, n.Bindings...)
			cur = nixparse.UnwrapParen(n.Body)
		default:
			return nil, nil, nil
		}
	}
	return nil, nil, nil
}

// evalStaticString resolves static strings, simple let-bound string identifiers,
// and interpolated strings like "${pname}-${version}" or "${finalAttrs.pname}-${finalAttrs.version}".
func (ix *fileIndexer) evalStaticString(e nixparse.Expr, local map[string]string) (string, bool) {
	if e == nil {
		return "", false
	}
	u := nixparse.UnwrapParen(e)
	switch n := u.(type) {
	case *nixparse.StringExpr:
		if s, ok := n.StaticString(); ok {
			return s, true
		}
		var b strings.Builder
		for _, p := range n.Parts {
			if !p.IsExpr {
				b.WriteString(p.Text)
				continue
			}
			val, ok := ix.evalStaticString(p.Expr, local)
			if !ok {
				return "", false
			}
			b.WriteString(val)
		}
		return b.String(), true
	case *nixparse.Ident:
		if v, ok := local[n.Name]; ok {
			return v, true
		}
		return ix.lookupStaticString(n.Name)
	case *nixparse.SelectExpr:
		if len(n.Path) == 1 && !n.Path[0].IsDynamic {
			if v, ok := local[n.Path[0].Static]; ok {
				return v, true
			}
		}
	}
	return "", false
}

// TraceFindings performs 3-channel source attribution for each BuildFinding:
//  1. Channel 1: exact `meta.position` / `unsafeGetAttrPos` from live probe or opts.Positions
//  2. Channel 2: workspace `nixparse` AST index match by `pname`/`name` & `src`
//  3. Channel 3: scope classification (`"user"`, `"overlay"`, `"upstream"`) with safe upstream fallback
func TraceFindings(ctx context.Context, opts TraceOptions, graph *closure.DrvGraph, findings []closure.BuildFinding) (*TraceReport, error) {
	root := normalizeWorkspaceRoot(opts.WorkspaceRoot)
	rep := &TraceReport{
		WorkspaceRoot: root,
		TotalFindings: len(findings),
		Traced:        make([]TracedFinding, 0, len(findings)),
	}

	// Channel 1: gather positions from pre-supplied map + optional live probe.
	positions := make(map[string]SourceLocation, len(opts.Positions))
	for k, v := range opts.Positions {
		positions[closure.StripDrvOutputSuffix(k)] = v
	}
	if opts.Probe != nil {
		probed, err := ProbePositions(ctx, *opts.Probe)
		if err != nil {
			rep.ProbeWarnings = append(rep.ProbeWarnings, err.Error())
		} else {
			for k, v := range probed {
				if _, exists := positions[k]; !exists {
					positions[k] = v
				}
			}
		}
	}

	// Channel 2: build or reuse workspace AST index.
	idx := opts.Index
	if idx == nil && root != "" {
		built, err := IndexWorkspace(root, opts.Excludes)
		if err != nil {
			return nil, err
		}
		idx = built
	}

	for _, f := range findings {
		tf := traceOneFinding(root, positions, idx, graph, f)
		switch tf.Scope {
		case ScopeUser:
			rep.UserCount++
		case ScopeOverlay:
			rep.OverlayCount++
		default:
			rep.UpstreamCount++
		}
		rep.Traced = append(rep.Traced, tf)
	}
	return rep, nil
}

func traceOneFinding(root string, positions map[string]SourceLocation, idx *WorkspaceIndex, graph *closure.DrvGraph, f closure.BuildFinding) TracedFinding {
	drvPath := closure.StripDrvOutputSuffix(f.DrvPath)
	var drv *closure.Derivation
	if graph != nil && drvPath != "" {
		drv = graph.Nodes[drvPath]
	}

	// Channel 1: exact eval position probe (`meta.position` / `unsafeGetAttrPos`).
	if loc, ok := positions[drvPath]; ok && loc.File != "" {
		cleanFile := cleanPathForCompare(loc.File)
		if isNixStorePath(cleanFile) {
			// Local flakes are evaluated from a `/nix/store/<hash>-source/` copy of the
			// repository: map the store copy back onto the workspace when it exists there.
			if local, ok := remapFlakeSourcePath(loc.File, root); ok {
				cleanFile = local
			}
		}
		if !isNixStorePath(cleanFile) && isWithinWorkspace(cleanFile, root) {
			site := matchSiteAtLocation(idx, cleanFile, loc.Line, f, drv)
			scope := ScopeUser
			if site != nil && site.IsOverlay {
				scope = ScopeOverlay
			}
			return TracedFinding{
				Finding:     f,
				Scope:       scope,
				File:        cleanFile,
				Line:        loc.Line,
				Col:         loc.Col,
				AttrPath:    loc.AttrPath,
				MatchMethod: MatchMetaPosition,
				Site:        site,
			}
		}
		// Upstream `meta.position` (e.g. /nix/store/…/nixpkgs/…): check if the workspace
		// has a local overlay site overriding this package before classifying as upstream.
		if idx != nil {
			if ovSite := matchBestSite(idx, root, f, drv, true); ovSite != nil {
				return TracedFinding{
					Finding:     f,
					Scope:       ScopeOverlay,
					File:        ovSite.File,
					Line:        ovSite.Line,
					Col:         ovSite.Col,
					AttrPath:    loc.AttrPath,
					MatchMethod: MatchOverlayAST,
					Site:        ovSite,
				}
			}
		}
		return TracedFinding{
			Finding:     f,
			Scope:       ScopeUpstream,
			File:        loc.File,
			Line:        loc.Line,
			Col:         loc.Col,
			AttrPath:    loc.AttrPath,
			MatchMethod: MatchMetaPosition,
			Site:        nil,
		}
	}

	// Channel 2: workspace AST index match by pname/name & src.
	if idx != nil {
		if site := matchBestSite(idx, root, f, drv, false); site != nil {
			scope := ScopeUser
			method := MatchASTIndex
			if site.IsOverlay {
				scope = ScopeOverlay
				method = MatchOverlayAST
			}
			return TracedFinding{
				Finding:     f,
				Scope:       scope,
				File:        site.File,
				Line:        site.Line,
				Col:         site.Col,
				MatchMethod: method,
				Site:        site,
			}
		}
	}

	// Channel 3: fallback upstream (never auto-edited).
	return TracedFinding{
		Finding:     f,
		Scope:       ScopeUpstream,
		MatchMethod: MatchUpstream,
		Site:        nil,
	}
}

func matchSiteAtLocation(idx *WorkspaceIndex, file string, line int, f closure.BuildFinding, drv *closure.Derivation) *IndexedDrvSite {
	if idx == nil {
		return nil
	}
	candidates := idx.ByFile[file]
	if len(candidates) == 0 {
		// Try symlink-resolved path match.
		for k, list := range idx.ByFile {
			if cleanPathForCompare(k) == file {
				candidates = list
				break
			}
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	// Drop sites sitting in a version-guarded branch this derivation cannot take.
	if _, version := findingNameVersion(f, drv); version != "" {
		kept := candidates[:0:0]
		for _, s := range candidates {
			if versionGuardSatisfied(s, version) {
				kept = append(kept, s)
			}
		}
		candidates = kept
	}
	if len(candidates) == 0 {
		return nil
	}
	if len(candidates) == 1 {
		return candidates[0]
	}
	// Prefer a site whose call span encloses `line`; otherwise closest line distance, breaking ties by name match.
	var best *IndexedDrvSite
	bestScore := -1_000_000
	for _, s := range candidates {
		score := 0
		if s.ParsedFile != nil {
			startLn, endLn := s.ParsedFile.SpanLines(s.CallSpan)
			if line >= startLn && line <= endLn {
				score += 1000 - (endLn - startLn) // innermost enclosing site wins
			}
		}
		dist := s.Line - line
		if dist < 0 {
			dist = -dist
		}
		score -= dist
		score += scoreSiteMatch(s, f, drv)
		if best == nil || score > bestScore {
			best = s
			bestScore = score
		}
	}
	return best
}

func matchBestSite(idx *WorkspaceIndex, root string, f closure.BuildFinding, drv *closure.Derivation, overlayOnly bool) *IndexedDrvSite {
	var best *IndexedDrvSite
	bestScore := 0
	for _, s := range idx.Sites {
		if overlayOnly && !s.IsOverlay {
			continue
		}
		if isNixStorePath(s.File) || !isWithinWorkspace(s.File, root) {
			continue
		}
		score := scoreSiteMatch(s, f, drv)
		if score <= 0 {
			continue
		}
		if best == nil || score > bestScore ||
			(score == bestScore && !s.IsOverlay && best.IsOverlay) {
			best = s
			bestScore = score
		}
	}
	return best
}

// findingNameVersion returns the derivation name and version for a finding,
// preferring drv.Env["version"] over the version parsed from the name.
func findingNameVersion(f closure.BuildFinding, drv *closure.Derivation) (string, string) {
	drvName := f.DrvName
	if drvName == "" && drv != nil {
		drvName = drv.ShortName()
	}
	if drvName == "" && f.DrvPath != "" {
		drvName = closure.StoreBasename(f.DrvPath)
	}
	version := ""
	if drv != nil {
		version = drv.Env["version"]
	}
	if version == "" {
		_, version = splitDrvNameVersion(drvName)
	}
	return drvName, version
}

func scoreSiteMatch(s *IndexedDrvSite, f closure.BuildFinding, drv *closure.Derivation) int {
	drvName, version := findingNameVersion(f, drv)
	pname := f.Pname
	if pname == "" && drv != nil {
		pname = drv.Env["pname"]
	}
	inferredPname, _ := splitDrvNameVersion(drvName)
	if pname == "" {
		pname = inferredPname
	}
	// A site inside an untaken `if lib.versionOlder pkg.version "B"` branch cannot
	// have produced this derivation.
	if !versionGuardSatisfied(s, version) {
		return 0
	}

	score := 0
	if drvName != "" && s.Name != "" && s.Name == drvName {
		score += 100
	}
	if pname != "" && s.Pname != "" && s.Pname == pname {
		score += 80
		if version != "" && s.Version != "" && s.Version == version {
			score += 20
		}
	}
	if score == 0 && drvName != "" && s.Pname != "" && hasVersionedPrefix(drvName, s.Pname) {
		score += 70
	}
	if s.EnclosingAttr != "" {
		if pname != "" && s.EnclosingAttr == pname {
			score += 55
		} else if drvName != "" && s.EnclosingAttr == drvName {
			score += 55
		}
	}

	// Bonus for matching `src` path basename against finding.SrcPaths / drv.Env["src"] / drv.InputSrcs.
	if score > 0 && s.SrcPath != "" {
		srcBase := filepath.Base(filepath.Clean(s.SrcPath))
		if srcBase == "." {
			srcBase = filepath.Base(filepath.Dir(s.File))
		}
		if srcBase != "" && srcMatchesFinding(srcBase, f, drv) {
			score += 40
		}
	}
	return score
}

func srcMatchesFinding(srcBase string, f closure.BuildFinding, drv *closure.Derivation) bool {
	check := func(p string) bool {
		if p == "" {
			return false
		}
		base := closure.StoreBasename(p)
		return base == srcBase || strings.HasSuffix(base, "-"+srcBase) || filepath.Base(p) == srcBase
	}
	for _, p := range f.SrcPaths {
		if check(p) {
			return true
		}
	}
	if drv != nil {
		if check(drv.Env["src"]) {
			return true
		}
		for _, p := range drv.InputSrcs {
			if check(p) {
				return true
			}
		}
	}
	return false
}

// splitDrvNameVersion splits "foo-bar-1.2.3" into ("foo-bar", "1.2.3").
func splitDrvNameVersion(name string) (string, string) {
	if name == "" {
		return "", ""
	}
	for i := 0; i < len(name)-1; i++ {
		if name[i] == '-' && name[i+1] >= '0' && name[i+1] <= '9' {
			return name[:i], name[i+1:]
		}
	}
	return name, ""
}

// hasVersionedPrefix reports whether drvName is `<pname>-<digit>...` (e.g. `bluez-5.87`
// for pname `bluez`), rejecting sibling packages that merely share a prefix such as
// `bluez-headers-5.87`.
func hasVersionedPrefix(drvName, pname string) bool {
	if !strings.HasPrefix(drvName, pname+"-") {
		return false
	}
	rest := drvName[len(pname)+1:]
	return rest != "" && rest[0] >= '0' && rest[0] <= '9'
}

// reFlakeSourceStorePath matches a flake source store copy such as
// `/nix/store/<32-char nixbase32 hash>-source/<relpath>`.
var reFlakeSourceStorePath = regexp.MustCompile(`^/nix/store/[0-9abcdfghijklmnpqrsvwxyz]{32}-source/(.+)$`)

// remapFlakeSourcePath maps a `/nix/store/<hash>-source/<relpath>` position (as returned by
// `meta.position` when evaluating a local flake) back onto `<root>/<relpath>` when that file
// exists in the workspace. When the flake lives in a subdirectory of the copied source tree,
// leading path components are stripped progressively, but those weaker matches are only
// accepted when the store copy is readable and byte-identical to the workspace file. A
// readable store copy that differs from the workspace file is never remapped (e.g. a
// nixpkgs `-source` input whose relative path happens to collide with a workspace file).
func remapFlakeSourcePath(storeFile, root string) (string, bool) {
	return remapFlakeSourcePathRead(storeFile, root, os.ReadFile)
}

// remapFlakeSourcePathRead is remapFlakeSourcePath with an injectable store-file reader.
func remapFlakeSourcePathRead(storeFile, root string, readStore func(string) ([]byte, error)) (string, bool) {
	if root == "" {
		return "", false
	}
	m := reFlakeSourceStorePath.FindStringSubmatch(filepath.ToSlash(filepath.Clean(storeFile)))
	if m == nil {
		return "", false
	}
	rel := m[1]
	if rel == "" || strings.HasPrefix(rel, "../") || rel == ".." {
		return "", false
	}
	storeBytes, storeErr := readStore(storeFile)
	parts := strings.Split(rel, "/")
	for i := 0; i < len(parts); i++ {
		cand := filepath.Join(append([]string{root}, parts[i:]...)...)
		info, err := os.Stat(cand)
		if err != nil || info.IsDir() {
			continue
		}
		if !isWithinWorkspace(cand, root) {
			continue
		}
		if storeErr == nil {
			localBytes, err := os.ReadFile(cand)
			if err != nil || !bytes.Equal(localBytes, storeBytes) {
				continue
			}
		} else if i > 0 {
			// Stripped (subdirectory) matches require content verification.
			continue
		}
		return cleanPathForCompare(cand), true
	}
	return "", false
}

// ScopeRank orders trace scopes for prioritization: user (0) < overlay (1) < upstream (2).
func ScopeRank(scope string) int {
	switch scope {
	case ScopeUser:
		return 0
	case ScopeOverlay:
		return 1
	default:
		return 2
	}
}

func findingSeverityRank(sev string) int {
	switch sev {
	case "error":
		return 3
	case "warning":
		return 2
	case "info":
		return 1
	default:
		return 0
	}
}

// PrioritizeTraced sorts rep.Traced so local findings are never hidden behind upstream ones
// (scope `user` -> `overlay` -> `upstream`, then severity, downstream impact, auto-fixability,
// rule ID, and drv path) and then truncates rep.Traced to topN entries (topN <= 0 keeps all).
// Summary counts (TotalFindings, UserCount, OverlayCount, UpstreamCount) are left untouched so
// they keep describing the full, untruncated finding set. It returns the kept findings in the
// same prioritized order, suitable for replacing a PlanAuditReport's Findings slice.
func PrioritizeTraced(rep *TraceReport, topN int) []closure.BuildFinding {
	if rep == nil {
		return nil
	}
	sort.SliceStable(rep.Traced, func(i, j int) bool {
		a, b := rep.Traced[i], rep.Traced[j]
		if ra, rb := ScopeRank(a.Scope), ScopeRank(b.Scope); ra != rb {
			return ra < rb
		}
		fa, fb := a.Finding, b.Finding
		if sa, sb := findingSeverityRank(fa.Severity), findingSeverityRank(fb.Severity); sa != sb {
			return sa > sb
		}
		if fa.ImpactDrvs != fb.ImpactDrvs {
			return fa.ImpactDrvs > fb.ImpactDrvs
		}
		if fa.AutoFixable != fb.AutoFixable {
			return fa.AutoFixable
		}
		if fa.RuleID != fb.RuleID {
			return fa.RuleID < fb.RuleID
		}
		return fa.DrvPath < fb.DrvPath
	})
	if topN > 0 && len(rep.Traced) > topN {
		rep.Traced = rep.Traced[:topN:topN]
	}
	kept := make([]closure.BuildFinding, len(rep.Traced))
	for i := range rep.Traced {
		kept[i] = rep.Traced[i].Finding
	}
	return kept
}

func isNixStorePath(p string) bool {
	if p == "" {
		return false
	}
	clean := filepath.Clean(p)
	return clean == "/nix/store" || strings.HasPrefix(clean, "/nix/store/")
}

func normalizeWorkspaceRoot(root string) string {
	if root == "" {
		return ""
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return filepath.Clean(root)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

func cleanPathForCompare(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

func isWithinWorkspace(file, root string) bool {
	if file == "" || root == "" {
		return false
	}
	if isNixStorePath(file) {
		return false
	}
	cf := cleanPathForCompare(file)
	cr := normalizeWorkspaceRoot(root)
	if isNixStorePath(cf) {
		return false
	}
	rel, err := filepath.Rel(cr, cf)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".."
}
