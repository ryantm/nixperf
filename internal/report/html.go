package report

import (
	"encoding/json"
	"fmt"
	"html"
	"strings"
)

// HTMLBadge represents a pill badge rendered in the page or section header.
type HTMLBadge struct {
	Text string
	Tone string // "", "good", "warn", "bad", "accent", "info"
}

// HTMLKPI represents a top-level metric card in the executive KPI strip.
type HTMLKPI struct {
	Label string
	Value string
	Sub   string
	Tone  string // "", "good", "warn", "bad", "accent"
}

// HTMLSection represents a content panel rendered inside an HTMLPage.
type HTMLSection struct {
	ID        string
	Title     string // plain-text heading (HTML-escaped)
	TitleHTML string // optional trusted HTML heading (overrides Title when non-empty)
	Subtitle  string // optional muted right-aligned subtitle (HTML-escaped)
	Badge     string // optional header pill badge (HTML-escaped)
	BadgeTone string // "", "good", "warn", "bad", "accent", "info"
	Tone      string // "", "good", "warn", "bad" (styles panel border/tint)
	NavLabel  string // optional short label for the sticky nav bar (defaults to Title)
	BodyHTML  string // raw trusted HTML fragment from section builders
}

// HTMLPage configures a standalone, zero-dependency HTML report document.
type HTMLPage struct {
	Title        string
	Subtitle     string
	MetaHTML     string // optional trusted HTML metadata row in the header
	BannerHTML   string // optional trusted HTML alert banner above the KPI grid
	Badges       []HTMLBadge
	KPIs         []HTMLKPI
	Sections     []HTMLSection
	ShowNav      bool // render sticky anchored section nav when >= 2 sections have IDs
	NoScript     bool // omit <script> tags entirely (uses CSS prefers-color-scheme only)
	HideThemeBtn bool // hide the theme toggle button (always hidden when NoScript is true)
	ExtraCSS     string
	ExtraJS      string
	Footer       string
}

// EscapeHTML escapes HTML metacharacters (&, <, >, ", ').
func EscapeHTML(s string) string {
	return html.EscapeString(s)
}

// SafeJSONForScript marshals v to JSON that is 100% safe to embed verbatim inside
// an inline <script> tag. In addition to encoding/json's HTML escaping, it guarantees
// that <, >, &, </script, <!--, and JS line terminators (U+2028, U+2029) cannot
// appear unescaped while preserving strict RFC 8259 JSON validity.
func SafeJSONForScript(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return escapeJSONForScript(string(raw)), nil
}

func escapeJSONForScript(s string) string {
	replacer := strings.NewReplacer(
		"<", `\u003c`,
		">", `\u003e`,
		"&", `\u0026`,
		"\u2028", `\u2028`,
		"\u2029", `\u2029`,
	)
	return replacer.Replace(s)
}

// SafeHref returns u if it uses an explicit safe scheme (http://, https://) or
// in-page anchor (#...), and "" otherwise to block javascript:/data: URL injection.
func SafeHref(u string) string {
	trimmed := strings.TrimSpace(u)
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") || strings.HasPrefix(trimmed, "#") {
		return trimmed
	}
	return ""
}

func normalizeTone(tone string) string {
	switch strings.ToLower(strings.TrimSpace(tone)) {
	case "good", "ok", "success", "improved":
		return "good"
	case "warn", "warning", "medium":
		return "warn"
	case "bad", "danger", "error", "high", "regressed":
		return "bad"
	case "accent", "primary":
		return "accent"
	case "info", "module":
		return "info"
	default:
		return "neutral"
	}
}

// RenderBadge renders a styled HTML pill badge with escaped text.
func RenderBadge(b HTMLBadge) string {
	if b.Text == "" {
		return ""
	}
	tone := normalizeTone(b.Tone)
	return fmt.Sprintf(`<span class="np-badge np-tone-%s">%s</span>`, tone, EscapeHTML(b.Text))
}

// RenderKPIs renders a responsive grid of KPI metric cards with escaped fields.
func RenderKPIs(kpis []HTMLKPI) string {
	if len(kpis) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<section class=\"np-kpis\">\n")
	for _, k := range kpis {
		tone := normalizeTone(k.Tone)
		cls := "np-kpi"
		valCls := "np-kpi-val"
		if tone != "neutral" {
			cls += " np-kpi-" + tone
			valCls += " np-fg-" + tone
		}
		fmt.Fprintf(&b, "<div class=\"%s\"><div class=\"np-kpi-label\">%s</div><div class=\"%s\">%s</div>",
			cls, EscapeHTML(k.Label), valCls, EscapeHTML(k.Value))
		if k.Sub != "" {
			fmt.Fprintf(&b, "<div class=\"np-kpi-sub\">%s</div>", EscapeHTML(k.Sub))
		}
		b.WriteString("</div>\n")
	}
	b.WriteString("</section>\n")
	return b.String()
}

// RenderTable renders an HTML-escaped responsive data table.
func RenderTable(headers []string, rows [][]string) string {
	var b strings.Builder
	b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n")
	if len(headers) > 0 {
		b.WriteString("<thead><tr>")
		for _, h := range headers {
			fmt.Fprintf(&b, "<th>%s</th>", EscapeHTML(h))
		}
		b.WriteString("</tr></thead>\n")
	}
	b.WriteString("<tbody>\n")
	for _, row := range rows {
		b.WriteString("<tr>")
		for _, cell := range row {
			fmt.Fprintf(&b, "<td>%s</td>", EscapeHTML(cell))
		}
		b.WriteString("</tr>\n")
	}
	b.WriteString("</tbody>\n</table></div>\n")
	return b.String()
}

// RenderCodeBlock renders an HTML-escaped monospaced code block.
func RenderCodeBlock(code string) string {
	return fmt.Sprintf("<pre class=\"np-code\"><code>%s</code></pre>\n", EscapeHTML(code))
}

// RenderDiffBlock renders an HTML-escaped unified diff block with colored
// addition (+), deletion (-), hunk header (@@), and file metadata lines.
func RenderDiffBlock(diff string) string {
	trimmed := strings.TrimRight(diff, "\n")
	var b strings.Builder
	b.WriteString("<pre class=\"np-diff\"><code>")
	if trimmed != "" {
		lines := strings.Split(trimmed, "\n")
		for _, line := range lines {
			cls := "diff-ctx"
			switch {
			case strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "diff --git "):
				cls = "diff-meta"
			case strings.HasPrefix(line, "@@"):
				cls = "diff-hunk"
			case strings.HasPrefix(line, "+"):
				cls = "diff-add"
			case strings.HasPrefix(line, "-"):
				cls = "diff-del"
			}
			fmt.Fprintf(&b, "<span class=\"diff-line %s\">%s</span>\n", cls, EscapeHTML(line))
		}
	}
	b.WriteString("</code></pre>\n")
	return b.String()
}

// RenderPage renders a complete, zero-dependency, standalone HTML5 document using
// the shared nixperf design system (dark/light aware via prefers-color-scheme and
// interactive theme toggle unless NoScript is true).
func RenderPage(p HTMLPage) string {
	title := p.Title
	if title == "" {
		title = "nixperf Report"
	}

	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	fmt.Fprintf(&b, "<title>%s</title>\n", EscapeHTML(title))
	b.WriteString("<style>\n")
	b.WriteString(sharedBaseCSS)
	if p.ExtraCSS != "" {
		b.WriteByte('\n')
		b.WriteString(p.ExtraCSS)
	}
	b.WriteString("\n</style>\n</head>\n<body>\n<div class=\"container\">\n")

	// Header
	b.WriteString("<header class=\"header\">\n<div class=\"header-main\">\n<h1>")
	b.WriteString(EscapeHTML(title))
	for _, badge := range p.Badges {
		if badge.Text != "" {
			b.WriteByte(' ')
			b.WriteString(RenderBadge(badge))
		}
	}
	b.WriteString("</h1>\n")
	if p.Subtitle != "" {
		fmt.Fprintf(&b, "<div class=\"subtitle\">%s</div>\n", EscapeHTML(p.Subtitle))
	}
	if p.MetaHTML != "" {
		b.WriteString(p.MetaHTML)
		if !strings.HasSuffix(p.MetaHTML, "\n") {
			b.WriteByte('\n')
		}
	}
	b.WriteString("</div>\n")
	if !p.NoScript && !p.HideThemeBtn {
		b.WriteString("<button id=\"themeToggle\" class=\"btn\" type=\"button\" title=\"Toggle light/dark theme\">Toggle Theme</button>\n")
	}
	b.WriteString("</header>\n")

	// Optional sticky section navigation bar
	if p.ShowNav {
		var navItems []HTMLSection
		for _, sec := range p.Sections {
			if sec.ID != "" && (sec.NavLabel != "" || sec.Title != "") {
				navItems = append(navItems, sec)
			}
		}
		if len(navItems) >= 2 {
			b.WriteString("<nav class=\"np-nav\" aria-label=\"Report sections\">\n")
			for i, sec := range navItems {
				lbl := sec.NavLabel
				if lbl == "" {
					lbl = sec.Title
				}
				cls := "np-nav-link"
				if i == 0 {
					cls += " active"
				}
				fmt.Fprintf(&b, "<a class=\"%s\" href=\"#%s\">%s</a>\n",
					cls, EscapeHTML(sec.ID), EscapeHTML(lbl))
			}
			b.WriteString("</nav>\n")
		}
	}

	// Optional alert banner above KPI strip
	if p.BannerHTML != "" {
		b.WriteString(p.BannerHTML)
		if !strings.HasSuffix(p.BannerHTML, "\n") {
			b.WriteByte('\n')
		}
	}

	// Executive KPI strip
	if len(p.KPIs) > 0 {
		b.WriteString(RenderKPIs(p.KPIs))
	}

	// Sections
	for _, sec := range p.Sections {
		secCls := "panel"
		if t := normalizeTone(sec.Tone); t != "neutral" {
			secCls += " panel-" + t
		}
		if sec.ID != "" {
			fmt.Fprintf(&b, "<section id=\"%s\" class=\"%s\">\n", EscapeHTML(sec.ID), secCls)
		} else {
			fmt.Fprintf(&b, "<section class=\"%s\">\n", secCls)
		}
		if sec.TitleHTML != "" || sec.Title != "" || sec.Badge != "" || sec.Subtitle != "" {
			b.WriteString("<div class=\"panel-head\"><h2>")
			if sec.TitleHTML != "" {
				b.WriteString(sec.TitleHTML)
			} else {
				b.WriteString(EscapeHTML(sec.Title))
			}
			if sec.Badge != "" {
				b.WriteByte(' ')
				b.WriteString(RenderBadge(HTMLBadge{Text: sec.Badge, Tone: sec.BadgeTone}))
			}
			b.WriteString("</h2>")
			if sec.Subtitle != "" {
				fmt.Fprintf(&b, "<span class=\"muted\">%s</span>", EscapeHTML(sec.Subtitle))
			}
			b.WriteString("</div>\n")
		}
		b.WriteString(sec.BodyHTML)
		if sec.BodyHTML != "" && !strings.HasSuffix(sec.BodyHTML, "\n") {
			b.WriteByte('\n')
		}
		b.WriteString("</section>\n")
	}

	// Footer
	footer := p.Footer
	if footer == "" {
		footer = "Generated by nixperf · Standalone self-contained HTML report (zero external dependencies)"
	}
	fmt.Fprintf(&b, "<footer class=\"footer\">%s</footer>\n", EscapeHTML(footer))
	b.WriteString("</div>\n")

	if !p.NoScript {
		b.WriteString("<script>\n")
		b.WriteString(sharedBaseJS)
		if p.ExtraJS != "" {
			b.WriteByte('\n')
			b.WriteString(p.ExtraJS)
		}
		b.WriteString("\n</script>\n")
	}
	b.WriteString("</body>\n</html>\n")
	return b.String()
}

const sharedBaseCSS = `
:root {
  --bg: #0d1117;
  --surface: #161b22;
  --surface-2: #21262d;
  --panel: #161b22;
  --panel-2: #21262d;
  --border: #30363d;
  --text: #e6edf3;
  --muted: #8b949e;
  --accent: #58a6ff;
  --accent-bg: rgba(88, 166, 255, 0.16);
  --good: #3fb950;
  --good-bg: rgba(63, 185, 80, 0.16);
  --warn: #d29922;
  --warn-bg: rgba(210, 153, 34, 0.18);
  --bad: #f85149;
  --bad-bg: rgba(248, 81, 73, 0.16);
  --info: #a371f7;
  --info-bg: rgba(163, 113, 247, 0.18);
  --code-bg: #0b0f14;
  --diff-add-bg: rgba(46, 160, 67, 0.18);
  --diff-add-fg: #7ee787;
  --diff-del-bg: rgba(248, 81, 73, 0.18);
  --diff-del-fg: #ffa198;
  --diff-hunk-bg: rgba(56, 139, 253, 0.14);
  --diff-hunk-fg: #79c0ff;
  --shadow: 0 8px 24px rgba(0, 0, 0, 0.35);
}
@media (prefers-color-scheme: light) {
  :root:not([data-theme="dark"]) {
    --bg: #f6f8fa;
    --surface: #ffffff;
    --surface-2: #f0f3f6;
    --panel: #ffffff;
    --panel-2: #f0f3f6;
    --border: #d0d7de;
    --text: #1f2328;
    --muted: #57606a;
    --accent: #0969da;
    --accent-bg: rgba(9, 105, 218, 0.12);
    --good: #1a7f37;
    --good-bg: #dafbe1;
    --warn: #9a6700;
    --warn-bg: #fff8c5;
    --bad: #cf222e;
    --bad-bg: #ffebe9;
    --info: #8250df;
    --info-bg: #fbefff;
    --code-bg: #f6f8fa;
    --diff-add-bg: #e6ffec;
    --diff-add-fg: #116329;
    --diff-del-bg: #ffebe9;
    --diff-del-fg: #82071e;
    --diff-hunk-bg: #ddf4ff;
    --diff-hunk-fg: #0550ae;
    --shadow: 0 8px 24px rgba(31, 35, 40, 0.12);
  }
}
:root[data-theme="light"] {
  --bg: #f6f8fa;
  --surface: #ffffff;
  --surface-2: #f0f3f6;
  --panel: #ffffff;
  --panel-2: #f0f3f6;
  --border: #d0d7de;
  --text: #1f2328;
  --muted: #57606a;
  --accent: #0969da;
  --accent-bg: rgba(9, 105, 218, 0.12);
  --good: #1a7f37;
  --good-bg: #dafbe1;
  --warn: #9a6700;
  --warn-bg: #fff8c5;
  --bad: #cf222e;
  --bad-bg: #ffebe9;
  --info: #8250df;
  --info-bg: #fbefff;
  --code-bg: #f6f8fa;
  --diff-add-bg: #e6ffec;
  --diff-add-fg: #116329;
  --diff-del-bg: #ffebe9;
  --diff-del-fg: #82071e;
  --diff-hunk-bg: #ddf4ff;
  --diff-hunk-fg: #0550ae;
  --shadow: 0 8px 24px rgba(31, 35, 40, 0.12);
}
* { box-sizing: border-box; }
html { scroll-behavior: smooth; }
body {
  margin: 0;
  font-family: ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
  background: var(--bg);
  color: var(--text);
  line-height: 1.5;
}
code, pre {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
}
code { font-size: 0.88em; }
.container {
  max-width: 1280px;
  margin: 0 auto;
  padding: 24px 20px 48px;
}
.header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 16px;
  margin-bottom: 18px;
  padding-bottom: 14px;
  border-bottom: 1px solid var(--border);
}
.header-main { min-width: 0; flex: 1; }
.header h1 {
  margin: 0 0 6px;
  font-size: 1.5rem;
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.subtitle { color: var(--muted); font-size: 0.9rem; margin-bottom: 6px; }
.meta {
  display: flex;
  gap: 14px;
  flex-wrap: wrap;
  align-items: center;
  font-size: 0.86rem;
  color: var(--muted);
}
.cmd {
  margin-top: 8px;
  padding: 8px 10px;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 6px;
  overflow-x: auto;
  font-size: 0.82rem;
  color: var(--muted);
  word-break: break-all;
}
.btn {
  background: var(--surface-2);
  color: var(--text);
  border: 1px solid var(--border);
  border-radius: 7px;
  padding: 6px 12px;
  font-size: 0.84rem;
  cursor: pointer;
  white-space: nowrap;
}
.btn:hover { border-color: var(--accent); background: var(--surface); }
.btn-sm { padding: 4px 9px; font-size: 0.79rem; }
.np-nav {
  position: sticky;
  top: 0;
  z-index: 50;
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
  padding: 10px 12px;
  margin-bottom: 18px;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 10px;
  box-shadow: var(--shadow);
}
.np-nav-link {
  color: var(--muted);
  text-decoration: none;
  font-size: 0.84rem;
  font-weight: 600;
  padding: 5px 12px;
  border-radius: 6px;
  border: 1px solid transparent;
}
.np-nav-link:hover { color: var(--text); background: var(--surface-2); }
.np-nav-link.active {
  color: var(--accent);
  background: var(--accent-bg);
  border-color: var(--accent);
}
.np-badge, .badge {
  display: inline-block;
  padding: 2px 9px;
  border-radius: 999px;
  font-size: 0.74rem;
  font-weight: 700;
  letter-spacing: 0.03em;
  vertical-align: middle;
}
.np-tone-neutral { background: var(--surface-2); color: var(--muted); }
.np-tone-accent { background: var(--accent-bg); color: var(--accent); }
.np-tone-good { background: var(--good-bg); color: var(--good); }
.np-tone-warn { background: var(--warn-bg); color: var(--warn); }
.np-tone-bad { background: var(--bad-bg); color: var(--bad); }
.np-tone-info { background: var(--info-bg); color: var(--info); }
.np-fg-good { color: var(--good); }
.np-fg-warn { color: var(--warn); }
.np-fg-bad { color: var(--bad); }
.np-fg-accent { color: var(--accent); }
.np-fg-info { color: var(--info); }
.np-kpis {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(190px, 1fr));
  gap: 12px;
  margin-bottom: 20px;
}
.np-kpi {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 10px;
  padding: 14px 16px;
}
.np-kpi-good { border-color: var(--good); }
.np-kpi-warn { border-color: var(--warn); }
.np-kpi-bad { border-color: var(--bad); }
.np-kpi-accent { border-color: var(--accent); }
.np-kpi-label {
  font-size: 0.76rem;
  text-transform: uppercase;
  letter-spacing: 0.04em;
  color: var(--muted);
}
.np-kpi-val {
  font-size: 1.45rem;
  font-weight: 700;
  margin: 4px 0;
  font-variant-numeric: tabular-nums;
}
.np-kpi-sub { font-size: 0.8rem; color: var(--muted); }
.panel {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 10px;
  padding: 18px 20px;
  margin-bottom: 18px;
  scroll-margin-top: 68px;
}
.panel-bad { border-color: var(--bad); background: var(--bad-bg); }
.panel-warn { border-color: var(--warn); }
.panel-good { border-color: var(--good); }
.panel h2 { margin: 0 0 12px; font-size: 1.12rem; }
.panel h3 { margin: 16px 0 10px; font-size: 0.96rem; }
.panel-head {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 10px;
  margin-bottom: 12px;
}
.panel-head h2 { margin: 0; display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.muted { color: var(--muted); font-size: 0.85rem; }
.table-wrap { overflow-x: auto; }
.data-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 0.86rem;
}
.data-table th, .data-table td {
  padding: 8px 10px;
  border-bottom: 1px solid var(--border);
  text-align: left;
  vertical-align: top;
}
.data-table th {
  color: var(--muted);
  font-weight: 600;
  font-size: 0.79rem;
  text-transform: uppercase;
  letter-spacing: 0.03em;
  white-space: nowrap;
}
.data-table th.num, .data-table td.num {
  text-align: right;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.np-code, .np-diff {
  margin: 8px 0 12px;
  padding: 10px 12px;
  background: var(--code-bg);
  border: 1px solid var(--border);
  border-radius: 8px;
  overflow-x: auto;
  font-size: 0.82rem;
  line-height: 1.45;
}
.np-diff { padding: 8px 0; }
.np-diff code { display: block; }
.diff-line { display: block; padding: 0 12px; white-space: pre; }
.diff-add { background: var(--diff-add-bg); color: var(--diff-add-fg); }
.diff-del { background: var(--diff-del-bg); color: var(--diff-del-fg); }
.diff-hunk { background: var(--diff-hunk-bg); color: var(--diff-hunk-fg); font-weight: 600; }
.diff-meta { color: var(--muted); font-weight: 600; }
.diff-ctx { color: var(--text); }
.footer {
  text-align: center;
  color: var(--muted);
  font-size: 0.8rem;
  margin-top: 24px;
  padding-bottom: 12px;
}
`

const sharedBaseJS = `
(function() {
  const root = document.documentElement;
  function effectiveTheme() {
    const explicit = root.getAttribute('data-theme');
    if (explicit === 'dark' || explicit === 'light') return explicit;
    if (window.matchMedia && window.matchMedia('(prefers-color-scheme: light)').matches) {
      return 'light';
    }
    return 'dark';
  }
  const themeBtn = document.getElementById('themeToggle');
  if (themeBtn) {
    themeBtn.addEventListener('click', function() {
      const next = effectiveTheme() === 'dark' ? 'light' : 'dark';
      root.setAttribute('data-theme', next);
      document.body.classList.toggle('light', next === 'light');
      document.dispatchEvent(new CustomEvent('nixperf:themechange', { detail: { theme: next } }));
    });
  }
  const navLinks = document.querySelectorAll('.np-nav-link');
  if (navLinks.length > 0) {
    navLinks.forEach(function(link) {
      link.addEventListener('click', function() {
        navLinks.forEach(function(el) { el.classList.remove('active'); });
        link.classList.add('active');
      });
    });
  }
})();
`
