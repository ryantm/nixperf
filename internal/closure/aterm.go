package closure

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DrvOutput represents one declared output of a Nix derivation.
type DrvOutput struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	HashAlgo string `json:"hash_algo,omitempty"`
	Hash     string `json:"hash,omitempty"`
}

// IsContentAddressed reports whether this output uses a content-addressed hash algorithm
// (covering both fixed-output derivations and floating CA derivations).
func (o DrvOutput) IsContentAddressed() bool {
	return o.HashAlgo != ""
}

// IsFixedOutput reports whether this output is a fixed-output derivation (FOD).
func (o DrvOutput) IsFixedOutput() bool {
	return o.HashAlgo != "" && o.Hash != ""
}

// IsFloatingCA reports whether this output is a floating content-addressed output
// (empty path, non-empty hashAlgo, empty hash).
func (o DrvOutput) IsFloatingCA() bool {
	return o.HashAlgo != "" && o.Hash == "" && o.Path == ""
}

// Derivation represents a parsed Nix `.drv` ATerm file.
type Derivation struct {
	Path      string              `json:"path"`
	Name      string              `json:"name"`
	Outputs   []DrvOutput         `json:"outputs"`
	InputDrvs map[string][]string `json:"input_drvs,omitempty"`
	InputSrcs []string            `json:"input_srcs,omitempty"`
	Platform  string              `json:"platform"`
	Builder   string              `json:"builder"`
	Args      []string            `json:"args,omitempty"`
	Env       map[string]string   `json:"env,omitempty"`
	RawSize   int                 `json:"raw_size"`
}

// ShortName returns the human-readable derivation name, preferring env["name"]
// and falling back to the store-hash-stripped basename of Path.
func (d *Derivation) ShortName() string {
	if d == nil {
		return ""
	}
	if d.Name != "" {
		return d.Name
	}
	return StoreBasename(d.Path)
}

// IsContentAddressed reports whether any output of this derivation is content-addressed.
func (d *Derivation) IsContentAddressed() bool {
	if d == nil {
		return false
	}
	for _, o := range d.Outputs {
		if o.IsContentAddressed() {
			return true
		}
	}
	return false
}

// IsFixedOutput reports whether all outputs (and at least one) are fixed-output.
func (d *Derivation) IsFixedOutput() bool {
	if d == nil || len(d.Outputs) == 0 {
		return false
	}
	for _, o := range d.Outputs {
		if !o.IsFixedOutput() {
			return false
		}
	}
	return true
}

// DrvEdge represents a dependency edge from a dependent derivation to one of its inputDrvs.
type DrvEdge struct {
	From    string   `json:"from"`
	To      string   `json:"to"`
	Outputs []string `json:"outputs,omitempty"`
}

// DrvGraph holds a transitive closure of Nix derivations and their dependency edges.
type DrvGraph struct {
	Roots          []string               `json:"roots"`
	Nodes          map[string]*Derivation `json:"nodes"`
	Edges          []DrvEdge              `json:"edges"`
	MissingDrvs    []string               `json:"missing_drvs,omitempty"`
	TotalDrvs      int                    `json:"total_drvs"`
	TotalInputSrcs int                    `json:"total_input_srcs"`
	TotalRawBytes  int64                  `json:"total_raw_bytes"`
}

// StripDrvOutputSuffix strips an optional Nix `!out` output selector suffix from a `.drv` path.
func StripDrvOutputSuffix(path string) string {
	path = strings.TrimSpace(path)
	if idx := strings.IndexByte(path, '!'); idx >= 0 {
		return path[:idx]
	}
	return path
}

// StoreBasename strips `/nix/store/<32-char-nixbase32-hash>-` (if present) and a trailing `.drv`.
func StoreBasename(storePath string) string {
	base := filepath.Base(StripDrvOutputSuffix(storePath))
	if len(base) > 33 && base[32] == '-' && isNixBase32(base[:32]) {
		base = base[33:]
	}
	base = strings.TrimSuffix(base, ".drv")
	return base
}

func isNixBase32(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		valid := (c >= '0' && c <= '9') ||
			(c >= 'a' && c <= 'z' && c != 'e' && c != 'o' && c != 'u' && c != 't')
		if !valid {
			return false
		}
	}
	return true
}

// atermParser is a zero-dependency recursive-descent parser for Nix `.drv` ATerm files.
type atermParser struct {
	data []byte
	pos  int
}

// ParseATerm parses a Nix `Derive([outputs],[inputDrvs],[inputSrcs],"platform","builder",[args],[env])`
// ATerm document into a Derivation.
func ParseATerm(data []byte, drvPath string) (*Derivation, error) {
	p := &atermParser{data: data}
	p.skipWS()
	if err := p.expectLiteral("Derive"); err != nil {
		return nil, fmt.Errorf("parse aterm %q: %w", drvPath, err)
	}
	p.skipWS()
	if err := p.expectByte('('); err != nil {
		return nil, fmt.Errorf("parse aterm %q: %w", drvPath, err)
	}

	outputs, err := p.parseOutputs()
	if err != nil {
		return nil, fmt.Errorf("parse aterm %q outputs: %w", drvPath, err)
	}
	if err := p.expectComma(); err != nil {
		return nil, fmt.Errorf("parse aterm %q after outputs: %w", drvPath, err)
	}

	inputDrvs, err := p.parseInputDrvs()
	if err != nil {
		return nil, fmt.Errorf("parse aterm %q inputDrvs: %w", drvPath, err)
	}
	if err := p.expectComma(); err != nil {
		return nil, fmt.Errorf("parse aterm %q after inputDrvs: %w", drvPath, err)
	}

	inputSrcs, err := p.parseStringList()
	if err != nil {
		return nil, fmt.Errorf("parse aterm %q inputSrcs: %w", drvPath, err)
	}
	if err := p.expectComma(); err != nil {
		return nil, fmt.Errorf("parse aterm %q after inputSrcs: %w", drvPath, err)
	}

	platform, err := p.parseString()
	if err != nil {
		return nil, fmt.Errorf("parse aterm %q platform: %w", drvPath, err)
	}
	if err := p.expectComma(); err != nil {
		return nil, fmt.Errorf("parse aterm %q after platform: %w", drvPath, err)
	}

	builder, err := p.parseString()
	if err != nil {
		return nil, fmt.Errorf("parse aterm %q builder: %w", drvPath, err)
	}
	if err := p.expectComma(); err != nil {
		return nil, fmt.Errorf("parse aterm %q after builder: %w", drvPath, err)
	}

	args, err := p.parseStringList()
	if err != nil {
		return nil, fmt.Errorf("parse aterm %q args: %w", drvPath, err)
	}
	if err := p.expectComma(); err != nil {
		return nil, fmt.Errorf("parse aterm %q after args: %w", drvPath, err)
	}

	env, err := p.parseEnv()
	if err != nil {
		return nil, fmt.Errorf("parse aterm %q env: %w", drvPath, err)
	}

	p.skipWS()
	if err := p.expectByte(')'); err != nil {
		return nil, fmt.Errorf("parse aterm %q closing paren: %w", drvPath, err)
	}
	p.skipWS()
	if p.pos != len(p.data) {
		return nil, fmt.Errorf("parse aterm %q: unexpected trailing content at offset %d", drvPath, p.pos)
	}

	canonicalPath := StripDrvOutputSuffix(drvPath)
	name := env["name"]
	if name == "" {
		name = StoreBasename(canonicalPath)
	}

	return &Derivation{
		Path:      canonicalPath,
		Name:      name,
		Outputs:   outputs,
		InputDrvs: inputDrvs,
		InputSrcs: inputSrcs,
		Platform:  platform,
		Builder:   builder,
		Args:      args,
		Env:       env,
		RawSize:   len(data),
	}, nil
}

func (p *atermParser) skipWS() {
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *atermParser) expectLiteral(lit string) error {
	if p.pos+len(lit) > len(p.data) || string(p.data[p.pos:p.pos+len(lit)]) != lit {
		return fmt.Errorf("expected %q at offset %d", lit, p.pos)
	}
	p.pos += len(lit)
	return nil
}

func (p *atermParser) expectByte(b byte) error {
	p.skipWS()
	if p.pos >= len(p.data) {
		return fmt.Errorf("unexpected EOF, expected %q at offset %d", b, p.pos)
	}
	if p.data[p.pos] != b {
		return fmt.Errorf("expected %q, got %q at offset %d", b, p.data[p.pos], p.pos)
	}
	p.pos++
	return nil
}

func (p *atermParser) expectComma() error {
	return p.expectByte(',')
}

// parseString parses a Nix ATerm quoted string, handling `\"`, `\\`, `\n`, `\t`, `\r`
// as well as arbitrary byte sequences and Nix's fallback `\c` -> `c`.
func (p *atermParser) parseString() (string, error) {
	p.skipWS()
	if p.pos >= len(p.data) {
		return "", fmt.Errorf("unexpected EOF expecting string at offset %d", p.pos)
	}
	if p.data[p.pos] != '"' {
		return "", fmt.Errorf("expected '\"', got %q at offset %d", p.data[p.pos], p.pos)
	}
	p.pos++ // consume opening quote

	// Fast path: scan ahead for an unescaped string (most strings have no escapes).
	start := p.pos
	hasEscape := false
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		if c == '"' {
			if !hasEscape {
				s := string(p.data[start:p.pos])
				p.pos++
				return s, nil
			}
			break
		}
		if c == '\\' {
			hasEscape = true
			break
		}
		p.pos++
	}

	if !hasEscape {
		return "", fmt.Errorf("unterminated string starting at offset %d", start-1)
	}

	// Slow path: decode escape sequences starting from where the first backslash was seen.
	var buf []byte
	buf = append(buf, p.data[start:p.pos]...)
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		p.pos++
		if c == '"' {
			return string(buf), nil
		}
		if c == '\\' {
			if p.pos >= len(p.data) {
				return "", fmt.Errorf("unterminated escape sequence at EOF (string started at offset %d)", start-1)
			}
			esc := p.data[p.pos]
			p.pos++
			switch esc {
			case 'n':
				buf = append(buf, '\n')
			case 'r':
				buf = append(buf, '\r')
			case 't':
				buf = append(buf, '\t')
			case '"':
				buf = append(buf, '"')
			case '\\':
				buf = append(buf, '\\')
			default:
				// Match Nix libstore/derivations.cc parseString behavior.
				buf = append(buf, esc)
			}
			continue
		}
		buf = append(buf, c)
	}
	return "", fmt.Errorf("unterminated string starting at offset %d", start-1)
}

func (p *atermParser) parseStringList() ([]string, error) {
	if err := p.expectByte('['); err != nil {
		return nil, err
	}
	p.skipWS()
	var out []string
	if p.pos < len(p.data) && p.data[p.pos] == ']' {
		p.pos++
		return out, nil
	}
	for {
		s, err := p.parseString()
		if err != nil {
			return nil, err
		}
		out = append(out, s)
		p.skipWS()
		if p.pos >= len(p.data) {
			return nil, fmt.Errorf("unterminated list at offset %d", p.pos)
		}
		if p.data[p.pos] == ']' {
			p.pos++
			return out, nil
		}
		if err := p.expectComma(); err != nil {
			return nil, err
		}
	}
}

func (p *atermParser) parseOutputs() ([]DrvOutput, error) {
	if err := p.expectByte('['); err != nil {
		return nil, err
	}
	p.skipWS()
	var out []DrvOutput
	if p.pos < len(p.data) && p.data[p.pos] == ']' {
		p.pos++
		return out, nil
	}
	for {
		if err := p.expectByte('('); err != nil {
			return nil, err
		}
		name, err := p.parseString()
		if err != nil {
			return nil, err
		}
		if err := p.expectComma(); err != nil {
			return nil, err
		}
		path, err := p.parseString()
		if err != nil {
			return nil, err
		}
		if err := p.expectComma(); err != nil {
			return nil, err
		}
		hashAlgo, err := p.parseString()
		if err != nil {
			return nil, err
		}
		if err := p.expectComma(); err != nil {
			return nil, err
		}
		hash, err := p.parseString()
		if err != nil {
			return nil, err
		}
		if err := p.expectByte(')'); err != nil {
			return nil, err
		}
		out = append(out, DrvOutput{
			Name:     name,
			Path:     path,
			HashAlgo: hashAlgo,
			Hash:     hash,
		})
		p.skipWS()
		if p.pos >= len(p.data) {
			return nil, fmt.Errorf("unterminated outputs list at offset %d", p.pos)
		}
		if p.data[p.pos] == ']' {
			p.pos++
			return out, nil
		}
		if err := p.expectComma(); err != nil {
			return nil, err
		}
	}
}

func (p *atermParser) parseInputDrvs() (map[string][]string, error) {
	if err := p.expectByte('['); err != nil {
		return nil, err
	}
	p.skipWS()
	res := make(map[string][]string)
	if p.pos < len(p.data) && p.data[p.pos] == ']' {
		p.pos++
		return res, nil
	}
	for {
		if err := p.expectByte('('); err != nil {
			return nil, err
		}
		drvPath, err := p.parseString()
		if err != nil {
			return nil, err
		}
		if err := p.expectComma(); err != nil {
			return nil, err
		}
		outputs, err := p.parseStringList()
		if err != nil {
			return nil, err
		}
		if err := p.expectByte(')'); err != nil {
			return nil, err
		}
		if existing, ok := res[drvPath]; ok {
			res[drvPath] = mergeUniqueSortedStrings(existing, outputs)
		} else {
			res[drvPath] = mergeUniqueSortedStrings(nil, outputs)
		}
		p.skipWS()
		if p.pos >= len(p.data) {
			return nil, fmt.Errorf("unterminated inputDrvs list at offset %d", p.pos)
		}
		if p.data[p.pos] == ']' {
			p.pos++
			return res, nil
		}
		if err := p.expectComma(); err != nil {
			return nil, err
		}
	}
}

func (p *atermParser) parseEnv() (map[string]string, error) {
	if err := p.expectByte('['); err != nil {
		return nil, err
	}
	p.skipWS()
	res := make(map[string]string)
	if p.pos < len(p.data) && p.data[p.pos] == ']' {
		p.pos++
		return res, nil
	}
	for {
		if err := p.expectByte('('); err != nil {
			return nil, err
		}
		key, err := p.parseString()
		if err != nil {
			return nil, err
		}
		if err := p.expectComma(); err != nil {
			return nil, err
		}
		val, err := p.parseString()
		if err != nil {
			return nil, err
		}
		if err := p.expectByte(')'); err != nil {
			return nil, err
		}
		res[key] = val
		p.skipWS()
		if p.pos >= len(p.data) {
			return nil, fmt.Errorf("unterminated env list at offset %d", p.pos)
		}
		if p.data[p.pos] == ']' {
			p.pos++
			return res, nil
		}
		if err := p.expectComma(); err != nil {
			return nil, err
		}
	}
}

func mergeUniqueSortedStrings(a, b []string) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, s := range a {
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	for _, s := range b {
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// EscapeATermString encodes a string using Nix ATerm escaping (`\"`, `\\`, `\n`, `\r`, `\t`).
func EscapeATermString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

// FormatATerm serializes a Derivation back into canonical Nix ATerm syntax.
func FormatATerm(d *Derivation) string {
	if d == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("Derive([")
	outputs := append([]DrvOutput(nil), d.Outputs...)
	sort.Slice(outputs, func(i, j int) bool { return outputs[i].Name < outputs[j].Name })
	for i, o := range outputs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('(')
		b.WriteString(EscapeATermString(o.Name))
		b.WriteByte(',')
		b.WriteString(EscapeATermString(o.Path))
		b.WriteByte(',')
		b.WriteString(EscapeATermString(o.HashAlgo))
		b.WriteByte(',')
		b.WriteString(EscapeATermString(o.Hash))
		b.WriteByte(')')
	}
	b.WriteString("],[")
	drvKeys := make([]string, 0, len(d.InputDrvs))
	for k := range d.InputDrvs {
		drvKeys = append(drvKeys, k)
	}
	sort.Strings(drvKeys)
	for i, k := range drvKeys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('(')
		b.WriteString(EscapeATermString(k))
		b.WriteString(",[")
		outs := mergeUniqueSortedStrings(nil, d.InputDrvs[k])
		for j, o := range outs {
			if j > 0 {
				b.WriteByte(',')
			}
			b.WriteString(EscapeATermString(o))
		}
		b.WriteString("])")
	}
	b.WriteString("],[")
	srcs := mergeUniqueSortedStrings(nil, d.InputSrcs)
	for i, s := range srcs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(EscapeATermString(s))
	}
	b.WriteString("],")
	b.WriteString(EscapeATermString(d.Platform))
	b.WriteByte(',')
	b.WriteString(EscapeATermString(d.Builder))
	b.WriteString(",[")
	for i, a := range d.Args {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(EscapeATermString(a))
	}
	b.WriteString("],[")
	envKeys := make([]string, 0, len(d.Env))
	for k := range d.Env {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	for i, k := range envKeys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('(')
		b.WriteString(EscapeATermString(k))
		b.WriteByte(',')
		b.WriteString(EscapeATermString(d.Env[k]))
		b.WriteByte(')')
	}
	b.WriteString("])")
	return b.String()
}

// ParseDrvFile reads and parses a `.drv` ATerm file from disk, tagging it with canonicalPath
// (or filePath if canonicalPath is empty).
func ParseDrvFile(filePath, canonicalPath string) (*Derivation, error) {
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}
	if canonicalPath == "" {
		canonicalPath = filePath
	}
	return ParseATerm(raw, canonicalPath)
}

// resolveDrvFile locates a derivation file either by basename in searchDirs or directly on disk.
func resolveDrvFile(drvPath string, searchDirs []string) (string, bool) {
	base := filepath.Base(drvPath)
	for _, dir := range searchDirs {
		if dir == "" {
			continue
		}
		cand := filepath.Join(dir, base)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand, true
		}
	}
	if info, err := os.Stat(drvPath); err == nil && !info.IsDir() {
		return drvPath, true
	}
	return "", false
}

// LoadClosure recursively parses rootPaths and all reachable transitive inputDrvs
// from `/nix/store` (or optional searchDirs such as an `iets eval --dump-drvs` directory).
func LoadClosure(rootPaths []string, searchDirs ...string) (*DrvGraph, error) {
	g := &DrvGraph{
		Nodes: make(map[string]*Derivation),
	}
	if len(rootPaths) == 0 {
		return g, nil
	}

	rootSeen := make(map[string]bool, len(rootPaths))
	queue := make([]string, 0, len(rootPaths))
	for _, rp := range rootPaths {
		clean := StripDrvOutputSuffix(rp)
		if clean == "" || rootSeen[clean] {
			continue
		}
		rootSeen[clean] = true
		g.Roots = append(g.Roots, clean)
		queue = append(queue, clean)
	}

	visited := make(map[string]bool, len(queue))
	missingSet := make(map[string]bool)

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if visited[cur] {
			continue
		}
		visited[cur] = true

		diskPath, ok := resolveDrvFile(cur, searchDirs)
		if !ok {
			if rootSeen[cur] {
				return nil, fmt.Errorf("root derivation not found: %s", cur)
			}
			missingSet[cur] = true
			continue
		}

		drv, err := ParseDrvFile(diskPath, cur)
		if err != nil {
			return nil, fmt.Errorf("failed to parse %s: %w", cur, err)
		}
		g.Nodes[cur] = drv

		depKeys := make([]string, 0, len(drv.InputDrvs))
		for dep := range drv.InputDrvs {
			depKeys = append(depKeys, dep)
		}
		sort.Strings(depKeys)
		for _, dep := range depKeys {
			if !visited[dep] {
				queue = append(queue, dep)
			}
		}
	}

	finalizeDrvGraph(g, missingSet)
	return g, nil
}

// LoadDumpDir loads all `.drv` files written by `iets eval --dump-drvs DIR` (plus any
// transitive dependencies resolvable via extraSearchDirs or `/nix/store`) and infers roots
// as derivations with zero incoming edges.
func LoadDumpDir(dir string, extraSearchDirs ...string) (*DrvGraph, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read dump dir %s: %w", dir, err)
	}

	searchDirs := append([]string{dir}, extraSearchDirs...)
	g := &DrvGraph{
		Nodes: make(map[string]*Derivation),
	}

	// First pass: parse every .drv file present in the dump directory.
	// iets writes basenames like `<hash>-<name>.drv` while ATerms reference `/nix/store/<hash>-<name>.drv`.
	var fileNames []string
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".drv") {
			continue
		}
		fileNames = append(fileNames, ent.Name())
	}
	sort.Strings(fileNames)

	if len(fileNames) == 0 {
		return g, nil
	}

	// Parse all files in dump dir and track both canonical `/nix/store/<name>` and local path mapping.
	// Inspect referenced inputDrvs first to preserve exact path prefix convention (e.g. `/nix/store/`
	// vs custom synthetic prefix in tests).
	parsedByBase := make(map[string]*Derivation, len(fileNames))
	prefixByBase := make(map[string]string, len(fileNames))
	for _, name := range fileNames {
		full := filepath.Join(dir, name)
		canonical := filepath.Join("/nix/store", name)
		drv, err := ParseDrvFile(full, canonical)
		if err != nil {
			return nil, fmt.Errorf("failed to parse dumped drv %s: %w", full, err)
		}
		parsedByBase[name] = drv
		for dep := range drv.InputDrvs {
			prefixByBase[filepath.Base(dep)] = dep
		}
	}

	// Assign canonical paths matching any references inside inputDrvs (fallback: `/nix/store/<base>`).
	queue := make([]string, 0, len(fileNames))
	visited := make(map[string]bool, len(fileNames))
	for _, name := range fileNames {
		drv := parsedByBase[name]
		canonical := filepath.Join("/nix/store", name)
		if ref, ok := prefixByBase[name]; ok {
			canonical = ref
		}
		drv.Path = canonical
		g.Nodes[canonical] = drv
		visited[canonical] = true
		for dep := range drv.InputDrvs {
			if !visited[dep] {
				queue = append(queue, dep)
			}
		}
	}
	sort.Strings(queue)

	// Second pass: resolve any remaining transitive inputDrvs (e.g. from /nix/store or extraSearchDirs).
	missingSet := make(map[string]bool)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if visited[cur] {
			continue
		}
		visited[cur] = true

		diskPath, ok := resolveDrvFile(cur, searchDirs)
		if !ok {
			missingSet[cur] = true
			continue
		}
		drv, err := ParseDrvFile(diskPath, cur)
		if err != nil {
			return nil, fmt.Errorf("failed to parse transitive drv %s: %w", cur, err)
		}
		g.Nodes[cur] = drv
		depKeys := make([]string, 0, len(drv.InputDrvs))
		for dep := range drv.InputDrvs {
			depKeys = append(depKeys, dep)
		}
		sort.Strings(depKeys)
		for _, dep := range depKeys {
			if !visited[dep] {
				queue = append(queue, dep)
			}
		}
	}

	// Infer roots: nodes that no other node depends on.
	hasParent := make(map[string]bool, len(g.Nodes))
	for _, drv := range g.Nodes {
		for dep := range drv.InputDrvs {
			if _, ok := g.Nodes[dep]; ok {
				hasParent[dep] = true
			}
		}
	}
	for p := range g.Nodes {
		if !hasParent[p] {
			g.Roots = append(g.Roots, p)
		}
	}
	sort.Strings(g.Roots)
	// Fallback if the graph is purely cyclic (every node has a parent).
	if len(g.Roots) == 0 && len(g.Nodes) > 0 {
		all := make([]string, 0, len(g.Nodes))
		for p := range g.Nodes {
			all = append(all, p)
		}
		sort.Strings(all)
		g.Roots = []string{all[0]}
	}

	finalizeDrvGraph(g, missingSet)
	return g, nil
}

func finalizeDrvGraph(g *DrvGraph, missingSet map[string]bool) {
	nodePaths := make([]string, 0, len(g.Nodes))
	for p := range g.Nodes {
		nodePaths = append(nodePaths, p)
	}
	sort.Strings(nodePaths)

	distinctSrcs := make(map[string]struct{})
	var totalRaw int64
	var edges []DrvEdge

	for _, from := range nodePaths {
		drv := g.Nodes[from]
		totalRaw += int64(drv.RawSize)
		for _, src := range drv.InputSrcs {
			distinctSrcs[src] = struct{}{}
		}
		depKeys := make([]string, 0, len(drv.InputDrvs))
		for dep := range drv.InputDrvs {
			depKeys = append(depKeys, dep)
		}
		sort.Strings(depKeys)
		for _, dep := range depKeys {
			edges = append(edges, DrvEdge{
				From:    from,
				To:      dep,
				Outputs: append([]string(nil), drv.InputDrvs[dep]...),
			})
		}
	}

	missing := make([]string, 0, len(missingSet))
	for m := range missingSet {
		missing = append(missing, m)
	}
	sort.Strings(missing)

	g.Edges = edges
	g.MissingDrvs = missing
	g.TotalDrvs = len(g.Nodes)
	g.TotalInputSrcs = len(distinctSrcs)
	g.TotalRawBytes = totalRaw
}
