package lint

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func TestDiagnosticDocsURLsInAllFormatters(t *testing.T) {
	src := []byte(`xs: builtins.foldl' (acc: x: acc ++ [ x ]) [] xs`)
	f := nixparse.ParseBytes("test.nix", src)
	diags := AnalyzeFile(f, Options{})
	if len(diags) == 0 {
		t.Fatal("expected at least one diagnostic")
	}
	wantURL := "https://ryantm.github.io/nixperf/rules/perf001/"
	if diags[0].DocsURL != wantURL {
		t.Fatalf("expected DocsURL %q, got %q", wantURL, diags[0].DocsURL)
	}

	res := &RunResult{FilesScanned: 1, BytesScanned: int64(len(src)), Diagnostics: diags}

	if out := FormatText(res); !strings.Contains(out, wantURL) {
		t.Errorf("FormatText missing docs URL %q:\n%s", wantURL, out)
	}
	if out := FormatLLM(res); !strings.Contains(out, wantURL) {
		t.Errorf("FormatLLM missing docs URL %q:\n%s", wantURL, out)
	}
	if out := FormatGitHub(res); !strings.Contains(out, wantURL) {
		t.Errorf("FormatGitHub missing docs URL %q:\n%s", wantURL, out)
	}
	jsonOut, err := FormatJSON(res)
	if err != nil || !strings.Contains(jsonOut, wantURL) {
		t.Errorf("FormatJSON missing docs URL %q (err=%v)", wantURL, err)
	}
	sarifOut, err := FormatSARIF(res)
	if err != nil || !strings.Contains(sarifOut, `"helpUri": "`+wantURL+`"`) {
		t.Errorf("FormatSARIF missing helpUri %q (err=%v)", wantURL, err)
	}
}

func TestDocsCoverAllRulesAndAnomalies(t *testing.T) {
	docsDir := filepath.Join("..", "..", "docs")
	tocBytes, err := os.ReadFile(filepath.Join(docsDir, "toc.md"))
	if err != nil {
		t.Skipf("docs/ directory not present in build sandbox: %v", err)
	}
	toc := string(tocBytes)

	for _, r := range Catalog() {
		slug := strings.ToLower(r.ID)
		wantURL := DocsBaseURL + "/rules/" + slug + "/"
		if r.DocsURL != wantURL {
			t.Errorf("rule %s: expected DocsURL %q, got %q", r.ID, wantURL, r.DocsURL)
		}
		if !strings.Contains(toc, "(#"+slug+")") {
			t.Errorf("docs/toc.md missing entry for %s (#%s)", r.ID, slug)
		}
		pagePath := filepath.Join(docsDir, "rules", slug+".md")
		body, err := os.ReadFile(pagePath)
		if err != nil {
			t.Errorf("missing docs page for %s at %s: %v", r.ID, pagePath, err)
			continue
		}
		if !strings.Contains(string(body), "{#"+slug+"}") {
			t.Errorf("docs page %s missing mmdoc anchor {#%s}", pagePath, slug)
		}
	}

	for i := 1; i <= 25; i++ {
		code := fmt.Sprintf("rt%03d", i)
		if !strings.Contains(toc, "(#"+code+")") {
			t.Errorf("docs/toc.md missing entry for %s (#%s)", strings.ToUpper(code), code)
		}
		pagePath := filepath.Join(docsDir, "anomalies", code+".md")
		body, err := os.ReadFile(pagePath)
		if err != nil {
			t.Errorf("missing docs page for %s at %s: %v", strings.ToUpper(code), pagePath, err)
			continue
		}
		if !strings.Contains(string(body), "{#"+code+"}") {
			t.Errorf("docs page %s missing mmdoc anchor {#%s}", pagePath, code)
		}
	}
}
