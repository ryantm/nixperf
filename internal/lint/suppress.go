package lint

import (
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

type suppressions struct {
	fileAll   bool
	fileRules map[string]bool
	lineAll   map[int]bool
	lineRules map[int]map[string]bool
}

func parseSuppressions(f *nixparse.File) *suppressions {
	s := &suppressions{
		fileRules: make(map[string]bool),
		lineAll:   make(map[int]bool),
		lineRules: make(map[int]map[string]bool),
	}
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
			rules := parseBracketRules(rest[len("ignore-file"):])
			if len(rules) == 0 {
				s.fileAll = true
			} else {
				for _, r := range rules {
					s.fileRules[normalizeRuleKey(r)] = true
				}
			}
		case strings.HasPrefix(rest, "ignore"):
			rules := parseBracketRules(rest[len("ignore"):])
			// Standalone comment lines suppress the next line; inline trailing comments suppress only their own line.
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
			if len(rules) == 0 {
				s.lineAll[targetLine] = true
			} else {
				if s.lineRules[targetLine] == nil {
					s.lineRules[targetLine] = make(map[string]bool)
				}
				for _, r := range rules {
					s.lineRules[targetLine][normalizeRuleKey(r)] = true
				}
			}
		}
	}
	return s
}

func parseBracketRules(s string) []string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[") {
		return nil
	}
	end := strings.Index(s, "]")
	if end < 0 {
		return nil
	}
	inner := s[1:end]
	parts := strings.Split(inner, ",")
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func normalizeRuleKey(k string) string {
	if r, ok := LookupRule(k); ok {
		return r.ID
	}
	return strings.ToUpper(strings.TrimSpace(k))
}

func (s *suppressions) isSuppressed(ruleID string, line int) bool {
	if s.fileAll || s.fileRules[ruleID] {
		return true
	}
	if s.lineAll[line] {
		return true
	}
	if m := s.lineRules[line]; m != nil && m[ruleID] {
		return true
	}
	return false
}
