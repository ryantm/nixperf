package config

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Config represents a parsed nixperf.toml (or .nixperf.toml) configuration file.
type Config struct {
	Preset      string     `json:"preset,omitempty"`
	MinSeverity string     `json:"min_severity,omitempty"`
	FailOn      string     `json:"fail_on,omitempty"`
	Evaluator   string     `json:"evaluator,omitempty"`
	Target      string     `json:"target,omitempty"`
	Color       string     `json:"color,omitempty"`
	Enable      []string   `json:"enable,omitempty"`
	Disable     []string   `json:"disable,omitempty"`
	Exclude     []string   `json:"exclude,omitempty"`
	Overrides   []Override `json:"overrides,omitempty"`
	SourcePath  string     `json:"source_path,omitempty"`
}

// Override customizes lint rules for files matching one or more glob patterns.
type Override struct {
	Paths       []string `json:"paths,omitempty"`
	Disable     []string `json:"disable,omitempty"`
	Enable      []string `json:"enable,omitempty"`
	MinSeverity string   `json:"min_severity,omitempty"`
}

// Discover walks up parent directories starting from startDir looking for
// "nixperf.toml" or ".nixperf.toml", stopping at the git repository root
// (a directory containing ".git") or the filesystem root. Returns "" if none found.
func Discover(startDir string) string {
	if startDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return ""
		}
		startDir = wd
	}
	abs, err := filepath.Abs(startDir)
	if err != nil {
		return ""
	}
	if info, err := os.Stat(abs); err == nil && !info.IsDir() {
		abs = filepath.Dir(abs)
	}

	dir := abs
	for {
		for _, name := range []string{"nixperf.toml", ".nixperf.toml"} {
			candidate := filepath.Join(dir, name)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate
			}
		}
		// Stop after inspecting the git root (do not escape the repository).
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// Load reads and parses a nixperf.toml configuration file from disk.
func Load(filePath string) (*Config, error) {
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", filePath, err)
	}
	cfg, err := Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("parse config %s: %w", filePath, err)
	}
	cfg.SourcePath = filePath
	return cfg, nil
}

// Parse parses nixperf.toml bytes using a zero-dependency hand-written TOML subset parser.
// Supports top-level keys (and optional [lint] section) plus [[overrides]] array-of-tables.
func Parse(data []byte) (*Config, error) {
	s := string(data)
	// Strip optional UTF-8 BOM.
	s = strings.TrimPrefix(s, "\xef\xbb\xbf")

	p := &tomlParser{
		src:  s,
		pos:  0,
		line: 1,
	}
	cfg := &Config{}
	var curOverride *Override
	sectionName := "top-level"

	for {
		p.skipWhitespaceAndComments()
		if p.eof() {
			break
		}

		// Table or array-of-tables header.
		if p.peek() == '[' {
			headerLine := p.line
			if p.hasPrefix("[[") {
				p.pos += 2
				p.skipInlineSpace()
				name, err := p.parseKey()
				if err != nil {
					return nil, fmt.Errorf("line %d: invalid array-of-tables header: %w", headerLine, err)
				}
				p.skipInlineSpace()
				if !p.hasPrefix("]]") {
					return nil, fmt.Errorf("line %d: expected ']]' to close [[%s]]", headerLine, name)
				}
				p.pos += 2
				if err := p.expectEndOfLine(); err != nil {
					return nil, err
				}
				if name != "overrides" {
					return nil, fmt.Errorf("line %d: unsupported table [[%s]] (expected [[overrides]])", headerLine, name)
				}
				cfg.Overrides = append(cfg.Overrides, Override{})
				curOverride = &cfg.Overrides[len(cfg.Overrides)-1]
				sectionName = "[[overrides]]"
				continue
			}

			p.pos++ // '['
			p.skipInlineSpace()
			name, err := p.parseKey()
			if err != nil {
				return nil, fmt.Errorf("line %d: invalid table header: %w", headerLine, err)
			}
			p.skipInlineSpace()
			if p.eof() || p.peek() != ']' {
				return nil, fmt.Errorf("line %d: expected ']' to close [%s]", headerLine, name)
			}
			p.pos++
			if err := p.expectEndOfLine(); err != nil {
				return nil, err
			}
			if name != "lint" {
				return nil, fmt.Errorf("line %d: unsupported table [%s]", headerLine, name)
			}
			curOverride = nil
			sectionName = "[lint]"
			continue
		}

		// Key = Value
		keyLine := p.line
		key, err := p.parseKey()
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", keyLine, err)
		}
		p.skipInlineSpace()
		if p.eof() || p.peek() != '=' {
			return nil, fmt.Errorf("line %d: expected '=' after key %q", keyLine, key)
		}
		p.pos++
		p.skipInlineSpace()

		if curOverride != nil {
			switch key {
			case "paths":
				arr, err := p.parseStringArray()
				if err != nil {
					return nil, fmt.Errorf("line %d: key %q: %w", keyLine, key, err)
				}
				curOverride.Paths = arr
			case "disable":
				arr, err := p.parseStringArray()
				if err != nil {
					return nil, fmt.Errorf("line %d: key %q: %w", keyLine, key, err)
				}
				curOverride.Disable = arr
			case "enable":
				arr, err := p.parseStringArray()
				if err != nil {
					return nil, fmt.Errorf("line %d: key %q: %w", keyLine, key, err)
				}
				curOverride.Enable = arr
			case "min_severity":
				val, err := p.parseString()
				if err != nil {
					return nil, fmt.Errorf("line %d: key %q: %w", keyLine, key, err)
				}
				curOverride.MinSeverity = val
			default:
				return nil, fmt.Errorf("line %d: unknown key %q in %s", keyLine, key, sectionName)
			}
		} else {
			switch key {
			case "preset":
				val, err := p.parseString()
				if err != nil {
					return nil, fmt.Errorf("line %d: key %q: %w", keyLine, key, err)
				}
				cfg.Preset = val
			case "min_severity":
				val, err := p.parseString()
				if err != nil {
					return nil, fmt.Errorf("line %d: key %q: %w", keyLine, key, err)
				}
				cfg.MinSeverity = val
			case "fail_on":
				val, err := p.parseString()
				if err != nil {
					return nil, fmt.Errorf("line %d: key %q: %w", keyLine, key, err)
				}
				cfg.FailOn = val
			case "evaluator":
				val, err := p.parseString()
				if err != nil {
					return nil, fmt.Errorf("line %d: key %q: %w", keyLine, key, err)
				}
				cfg.Evaluator = val
			case "target":
				val, err := p.parseString()
				if err != nil {
					return nil, fmt.Errorf("line %d: key %q: %w", keyLine, key, err)
				}
				cfg.Target = val
			case "color":
				val, err := p.parseStringOrBoolColor()
				if err != nil {
					return nil, fmt.Errorf("line %d: key %q: %w", keyLine, key, err)
				}
				cfg.Color = val
			case "enable":
				arr, err := p.parseStringArray()
				if err != nil {
					return nil, fmt.Errorf("line %d: key %q: %w", keyLine, key, err)
				}
				cfg.Enable = arr
			case "disable":
				arr, err := p.parseStringArray()
				if err != nil {
					return nil, fmt.Errorf("line %d: key %q: %w", keyLine, key, err)
				}
				cfg.Disable = arr
			case "exclude":
				arr, err := p.parseStringArray()
				if err != nil {
					return nil, fmt.Errorf("line %d: key %q: %w", keyLine, key, err)
				}
				cfg.Exclude = arr
			default:
				return nil, fmt.Errorf("line %d: unknown key %q in %s", keyLine, key, sectionName)
			}
		}

		if err := p.expectEndOfLine(); err != nil {
			return nil, err
		}
	}

	return cfg, nil
}

// MatchingOverrides returns every [[overrides]] entry whose paths match relPath, in declaration order.
func (c *Config) MatchingOverrides(relPath string) []Override {
	if c == nil || len(c.Overrides) == 0 {
		return nil
	}
	var matched []Override
	for _, ov := range c.Overrides {
		if ov.MatchesPath(relPath) {
			matched = append(matched, ov)
		}
	}
	return matched
}

// MatchesOverride returns the effective merged Override for relPath if at least one
// [[overrides]] block matches relPath (supporting glob and ** patterns), or nil otherwise.
// When multiple [[overrides]] match, later entries take precedence for MinSeverity and
// rule Enable/Disable toggles.
func (c *Config) MatchesOverride(relPath string) *Override {
	matched := c.MatchingOverrides(relPath)
	if len(matched) == 0 {
		return nil
	}
	eff := &Override{}
	enabledSet := make(map[string]bool)
	disabledSet := make(map[string]bool)
	var enableOrder, disableOrder []string

	for _, ov := range matched {
		eff.Paths = append(eff.Paths, ov.Paths...)
		if ov.MinSeverity != "" {
			eff.MinSeverity = ov.MinSeverity
		}
		for _, r := range ov.Disable {
			if !disabledSet[r] {
				disabledSet[r] = true
				disableOrder = append(disableOrder, r)
			}
			delete(enabledSet, r)
		}
		for _, r := range ov.Enable {
			if !enabledSet[r] {
				enabledSet[r] = true
				enableOrder = append(enableOrder, r)
			}
			delete(disabledSet, r)
		}
	}

	for _, r := range enableOrder {
		if enabledSet[r] {
			eff.Enable = append(eff.Enable, r)
		}
	}
	for _, r := range disableOrder {
		if disabledSet[r] {
			eff.Disable = append(eff.Disable, r)
		}
	}
	return eff
}

// MatchesPath reports whether relPath matches any glob pattern in ov.Paths.
func (ov Override) MatchesPath(relPath string) bool {
	for _, pat := range ov.Paths {
		if MatchGlob(pat, relPath) {
			return true
		}
	}
	return false
}

// MatchGlob matches a relative file path against a glob pattern supporting
// '*', '?', character classes '[...]', and recursive '**' directory wildcards.
// Patterns without '/' match against either the file's basename or the full path
// (standard .gitignore / ruff convention), while patterns with '/' match path segments.
func MatchGlob(pattern, relPath string) bool {
	pat := filepath.ToSlash(strings.TrimSpace(pattern))
	if pat == "" {
		return false
	}
	rel := normalizeRelPath(relPath)
	if rel == "" {
		return false
	}

	anchored := false
	if strings.HasPrefix(pat, "/") {
		pat = strings.TrimPrefix(pat, "/")
		anchored = true
	} else if strings.HasPrefix(pat, "./") {
		pat = strings.TrimPrefix(pat, "./")
		anchored = true
	}
	pat = strings.TrimSuffix(pat, "/")
	if pat == "" {
		return false
	}

	// Unanchored basename pattern (e.g., "*.test.nix" or "flake.nix").
	if !anchored && !strings.Contains(pat, "/") {
		if matchSegment(pat, path.Base(rel)) {
			return true
		}
		return matchSegment(pat, rel)
	}

	patSegs := splitNonEmpty(pat)
	pathSegs := splitNonEmpty(rel)
	return matchSegments(patSegs, pathSegs)
}

func normalizeRelPath(p string) string {
	s := filepath.ToSlash(strings.TrimSpace(p))
	for strings.HasPrefix(s, "./") {
		s = strings.TrimPrefix(s, "./")
	}
	s = strings.TrimPrefix(s, "/")
	if s == "" || s == "." {
		return ""
	}
	cleaned := path.Clean(s)
	if cleaned == "." {
		return ""
	}
	return cleaned
}

func splitNonEmpty(s string) []string {
	raw := strings.Split(s, "/")
	out := make([]string, 0, len(raw))
	for _, seg := range raw {
		if seg != "" {
			out = append(out, seg)
		}
	}
	return out
}

// matchSegments performs deterministic O(P*S) dynamic programming over path segments,
// where "**" matches zero or more path segments.
func matchSegments(patSegs, pathSegs []string) bool {
	pLen, sLen := len(patSegs), len(pathSegs)
	// dp[i][j]: patSegs[i:] matches pathSegs[j:]
	dp := make([][]bool, pLen+1)
	for i := range dp {
		dp[i] = make([]bool, sLen+1)
	}
	dp[pLen][sLen] = true
	for i := pLen - 1; i >= 0; i-- {
		if patSegs[i] == "**" {
			dp[i][sLen] = dp[i+1][sLen]
		}
	}
	for i := pLen - 1; i >= 0; i-- {
		for j := sLen - 1; j >= 0; j-- {
			if patSegs[i] == "**" {
				// Match zero segments (i+1, j) or consume one segment (i, j+1).
				dp[i][j] = dp[i+1][j] || dp[i][j+1]
			} else if matchSegment(patSegs[i], pathSegs[j]) {
				dp[i][j] = dp[i+1][j+1]
			}
		}
	}
	return dp[0][0]
}

func matchSegment(pat, seg string) bool {
	// Collapse any inline "**" inside a single segment into "*".
	for strings.Contains(pat, "**") {
		pat = strings.ReplaceAll(pat, "**", "*")
	}
	ok, err := path.Match(pat, seg)
	return err == nil && ok
}

// --- Hand-written zero-dependency TOML subset parser ---

type tomlParser struct {
	src  string
	pos  int
	line int
}

func (p *tomlParser) eof() bool {
	return p.pos >= len(p.src)
}

func (p *tomlParser) peek() byte {
	return p.src[p.pos]
}

func (p *tomlParser) hasPrefix(prefix string) bool {
	return strings.HasPrefix(p.src[p.pos:], prefix)
}

func (p *tomlParser) skipInlineSpace() {
	for !p.eof() {
		c := p.peek()
		if c == ' ' || c == '\t' {
			p.pos++
		} else {
			break
		}
	}
}

func (p *tomlParser) skipWhitespaceAndComments() {
	for !p.eof() {
		c := p.peek()
		switch c {
		case ' ', '\t', '\r':
			p.pos++
		case '\n':
			p.pos++
			p.line++
		case '#':
			for !p.eof() && p.peek() != '\n' {
				p.pos++
			}
		default:
			return
		}
	}
}

func (p *tomlParser) expectEndOfLine() error {
	p.skipInlineSpace()
	if p.eof() {
		return nil
	}
	if p.peek() == '#' {
		for !p.eof() && p.peek() != '\n' {
			p.pos++
		}
	}
	if p.eof() {
		return nil
	}
	if p.peek() == '\r' {
		p.pos++
		if !p.eof() && p.peek() == '\n' {
			p.pos++
			p.line++
			return nil
		}
		return nil
	}
	if p.peek() == '\n' {
		p.pos++
		p.line++
		return nil
	}
	return fmt.Errorf("line %d: unexpected trailing token %q", p.line, p.restOfLine())
}

func (p *tomlParser) restOfLine() string {
	end := p.pos
	for end < len(p.src) && p.src[end] != '\n' && p.src[end] != '\r' {
		end++
	}
	s := p.src[p.pos:end]
	if len(s) > 32 {
		s = s[:32] + "..."
	}
	return s
}

func (p *tomlParser) parseKey() (string, error) {
	if p.eof() {
		return "", fmt.Errorf("unexpected end of input expecting key")
	}
	if p.peek() == '"' || p.peek() == '\'' {
		return p.parseString()
	}
	start := p.pos
	for !p.eof() {
		c := p.peek()
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			p.pos++
		} else {
			break
		}
	}
	if p.pos == start {
		return "", fmt.Errorf("expected key, got %q", p.restOfLine())
	}
	return p.src[start:p.pos], nil
}

func (p *tomlParser) parseStringOrBoolColor() (string, error) {
	if p.eof() {
		return "", fmt.Errorf("expected string or boolean value")
	}
	if p.peek() == '"' || p.peek() == '\'' {
		return p.parseString()
	}
	if p.hasPrefix("true") && (p.pos+4 >= len(p.src) || isValueDelimiter(p.src[p.pos+4])) {
		p.pos += 4
		return "always", nil
	}
	if p.hasPrefix("false") && (p.pos+5 >= len(p.src) || isValueDelimiter(p.src[p.pos+5])) {
		p.pos += 5
		return "never", nil
	}
	return "", fmt.Errorf("expected string or boolean for color, got %q", p.restOfLine())
}

func isValueDelimiter(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '#' || b == ',' || b == ']'
}

func (p *tomlParser) parseString() (string, error) {
	if p.eof() {
		return "", fmt.Errorf("expected string value")
	}
	quote := p.peek()
	if quote == '\'' {
		// Literal string: no escaping, single-line.
		p.pos++
		start := p.pos
		for !p.eof() {
			c := p.peek()
			if c == '\'' {
				val := p.src[start:p.pos]
				p.pos++
				return val, nil
			}
			if c == '\n' || c == '\r' {
				return "", fmt.Errorf("unterminated literal string")
			}
			p.pos++
		}
		return "", fmt.Errorf("unterminated literal string")
	}
	if quote != '"' {
		return "", fmt.Errorf("expected quoted string, got %q", p.restOfLine())
	}
	p.pos++ // opening '"'
	var b strings.Builder
	for !p.eof() {
		c := p.peek()
		if c == '"' {
			p.pos++
			return b.String(), nil
		}
		if c == '\n' || c == '\r' {
			return "", fmt.Errorf("unterminated string literal")
		}
		if c == '\\' {
			p.pos++
			if p.eof() {
				return "", fmt.Errorf("unterminated escape sequence")
			}
			esc := p.peek()
			p.pos++
			switch esc {
			case '"':
				b.WriteByte('"')
			case '\\':
				b.WriteByte('\\')
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'u', 'U':
				digits := 4
				if esc == 'U' {
					digits = 8
				}
				if p.pos+digits > len(p.src) {
					return "", fmt.Errorf("incomplete unicode escape \\%c", esc)
				}
				hexStr := p.src[p.pos : p.pos+digits]
				p.pos += digits
				cp, err := strconv.ParseUint(hexStr, 16, 32)
				if err != nil || !utf8.ValidRune(rune(cp)) {
					return "", fmt.Errorf("invalid unicode escape \\%c%s", esc, hexStr)
				}
				b.WriteRune(rune(cp))
			default:
				return "", fmt.Errorf("invalid escape sequence \\%c", esc)
			}
			continue
		}
		b.WriteByte(c)
		p.pos++
	}
	return "", fmt.Errorf("unterminated string literal")
}

func (p *tomlParser) parseStringArray() ([]string, error) {
	if p.eof() || p.peek() != '[' {
		return nil, fmt.Errorf("expected '[' for array, got %q", p.restOfLine())
	}
	openLine := p.line
	p.pos++ // '['
	items := []string{}
	for {
		p.skipWhitespaceAndComments()
		if p.eof() {
			return nil, fmt.Errorf("unterminated array starting on line %d", openLine)
		}
		if p.peek() == ']' {
			p.pos++
			return items, nil
		}
		val, err := p.parseString()
		if err != nil {
			return nil, fmt.Errorf("line %d: array element: %w", p.line, err)
		}
		items = append(items, val)

		p.skipWhitespaceAndComments()
		if p.eof() {
			return nil, fmt.Errorf("unterminated array starting on line %d", openLine)
		}
		if p.peek() == ',' {
			p.pos++
			continue
		}
		if p.peek() == ']' {
			p.pos++
			return items, nil
		}
		return nil, fmt.Errorf("line %d: expected ',' or ']' in array, got %q", p.line, p.restOfLine())
	}
}
