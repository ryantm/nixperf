package report

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSafeJSONForScriptXSSAndRoundTrip(t *testing.T) {
	type payload struct {
		Name    string `json:"name"`
		Comment string `json:"comment"`
		Script  string `json:"script"`
		LineSep string `json:"line_sep"`
	}
	in := payload{
		Name:    `<img src=x onerror=alert(1)> & "quotes"`,
		Comment: `<!-- html comment -->`,
		Script:  `</script><script>alert('xss')</script></SCRIPT>`,
		LineSep: "before\u2028middle\u2029after",
	}

	got, err := SafeJSONForScript(in)
	if err != nil {
		t.Fatalf("SafeJSONForScript failed: %v", err)
	}

	for _, forbidden := range []string{"<", ">", "&", "</script", "<!--", "\u2028", "\u2029"} {
		if strings.Contains(strings.ToLower(got), forbidden) {
			t.Fatalf("SafeJSONForScript leaked forbidden sequence %q in %s", forbidden, got)
		}
	}

	// Must remain valid RFC 8259 JSON that decodes back identically.
	var decoded payload
	if err := json.Unmarshal([]byte(got), &decoded); err != nil {
		t.Fatalf("SafeJSONForScript output is not valid JSON: %v\n%s", err, got)
	}
	if decoded != in {
		t.Fatalf("JSON round-trip mismatch:\ngot:  %+v\nwant: %+v", decoded, in)
	}
}

func TestSafeHref(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://ryantm.github.io/nixperf/rules/perf001/", "https://ryantm.github.io/nixperf/rules/perf001/"},
		{"http://example.com/a", "http://example.com/a"},
		{"#flamegraph", "#flamegraph"},
		{"javascript:alert(1)", ""},
		{"  JAVASCRIPT:alert(1)", ""},
		{"data:text/html,<script>alert(1)</script>", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := SafeHref(tc.in); got != tc.want {
			t.Errorf("SafeHref(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRenderTableCodeAndDiffEscaping(t *testing.T) {
	tbl := RenderTable(
		[]string{"<Col>", "Value"},
		[][]string{
			{`<script>alert(1)</script>`, `a & b > c`},
		},
	)
	if strings.Contains(tbl, "<script>") || strings.Contains(tbl, "<Col>") {
		t.Fatalf("RenderTable failed to escape HTML: %s", tbl)
	}
	if !strings.Contains(tbl, "&lt;script&gt;alert(1)&lt;/script&gt;") || !strings.Contains(tbl, "&lt;Col&gt;") {
		t.Fatalf("RenderTable missing escaped content: %s", tbl)
	}

	code := RenderCodeBlock(`let x = "<script>"; in x`)
	if strings.Contains(code, "<script>") || !strings.Contains(code, "&lt;script&gt;") {
		t.Fatalf("RenderCodeBlock failed to escape HTML: %s", code)
	}

	diff := strings.Join([]string{
		"--- a/foo.nix",
		"+++ b/foo.nix",
		"@@ -1,3 +1,3 @@",
		" let",
		"-  old = \"<script>bad</script>\";",
		"+  new = builtins.concatMap f xs;",
		" in new",
	}, "\n")
	diffHTML := RenderDiffBlock(diff)
	if strings.Contains(diffHTML, "<script>") {
		t.Fatalf("RenderDiffBlock failed to escape HTML: %s", diffHTML)
	}
	for _, want := range []string{
		`class="diff-line diff-meta"`,
		`class="diff-line diff-hunk"`,
		`class="diff-line diff-del"`,
		`class="diff-line diff-add"`,
		`class="diff-line diff-ctx"`,
		`&lt;script&gt;bad&lt;/script&gt;`,
	} {
		if !strings.Contains(diffHTML, want) {
			t.Errorf("RenderDiffBlock missing %q:\n%s", want, diffHTML)
		}
	}
}

func TestRenderPageFullAndNoScriptMode(t *testing.T) {
	xss := `<script>alert(1)</script>" onmouseover="x"`
	page := RenderPage(HTMLPage{
		Title:    "Studio " + xss,
		Subtitle: "Sub " + xss,
		Badges: []HTMLBadge{
			{Text: "nix", Tone: "accent"},
			{Text: xss, Tone: "bad"},
		},
		KPIs: []HTMLKPI{
			{Label: "Wall Time", Value: "123.4 ms", Sub: "median", Tone: "good"},
			{Label: xss, Value: "42", Sub: xss, Tone: "warn"},
		},
		Sections: []HTMLSection{
			{ID: "overview", Title: "Overview", Badge: "ok", BadgeTone: "good", BodyHTML: "<p>Hello</p>"},
			{ID: "details", Title: "Details " + xss, NavLabel: "Details", BodyHTML: RenderTable([]string{"K"}, [][]string{{xss}})},
		},
		ShowNav: true,
		Footer:  "Footer " + xss,
	})

	for _, want := range []string{
		"<!DOCTYPE html>",
		"prefers-color-scheme: light",
		`id="themeToggle"`,
		`class="np-nav"`,
		`href="#overview"`,
		`href="#details"`,
		`np-kpi-good`,
		`np-kpi-warn`,
		"&lt;script&gt;alert(1)&lt;/script&gt;",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("RenderPage missing %q", want)
		}
	}
	if strings.Contains(page, `<script>alert(1)`) || strings.Contains(page, `onmouseover="x"`) {
		t.Fatalf("RenderPage leaked unescaped XSS payload")
	}
	if strings.Contains(page, "<script src=") || strings.Contains(page, "<link rel=\"stylesheet\"") {
		t.Fatalf("RenderPage must remain zero-dependency")
	}

	// NoScript mode must omit <script> and </script> completely while retaining prefers-color-scheme CSS.
	staticPage := RenderPage(HTMLPage{
		Title:    "Static " + xss,
		NoScript: true,
		KPIs:     []HTMLKPI{{Label: "Items", Value: "3", Tone: "accent"}},
		Sections: []HTMLSection{{Title: "Table", BodyHTML: RenderTable([]string{"A"}, [][]string{{xss}})}},
	})
	for _, bad := range []string{"<script>", "</script>", `id="themeToggle"`} {
		if strings.Contains(staticPage, bad) {
			t.Fatalf("NoScript RenderPage must not contain %q", bad)
		}
	}
	if !strings.Contains(staticPage, "prefers-color-scheme: light") {
		t.Fatalf("NoScript RenderPage missing prefers-color-scheme CSS")
	}
}
