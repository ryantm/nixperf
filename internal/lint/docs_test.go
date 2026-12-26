package lint

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/buildprof"
	"github.com/ryantm/nixperf/internal/closure"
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

	for i := 1; i <= 31; i++ {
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

	// Build Performance guide
	if !strings.Contains(toc, "(#build-performance)") {
		t.Errorf("docs/toc.md missing entry for #build-performance")
	}
	if body, err := os.ReadFile(filepath.Join(docsDir, "build-performance.md")); err != nil {
		t.Errorf("missing docs/build-performance.md: %v", err)
	} else if !strings.Contains(string(body), "{#build-performance}") {
		t.Errorf("docs/build-performance.md missing mmdoc anchor {#build-performance}")
	}

	// Build-Plan Rules (BLD001-BLD014)
	bldRules := closure.CatalogBuildRules()
	if len(bldRules) == 0 {
		t.Errorf("closure.CatalogBuildRules() returned empty catalog")
	}
	for _, r := range bldRules {
		slug := strings.ToLower(r.ID)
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

	// Build Runtime Anomalies (BRT001-BRT008)
	brtAnomalies := buildprof.CatalogAnomalies()
	if len(brtAnomalies) == 0 {
		t.Errorf("buildprof.CatalogAnomalies() returned empty catalog")
	}
	for _, a := range brtAnomalies {
		slug := strings.ToLower(a.Code)
		wantURL := buildprof.DocsBaseURL + "/anomalies/" + slug + "/"
		if a.DocsURL != wantURL {
			t.Errorf("build anomaly %s: expected DocsURL %q, got %q", a.Code, wantURL, a.DocsURL)
		}
		if !strings.Contains(toc, "(#"+slug+")") {
			t.Errorf("docs/toc.md missing entry for %s (#%s)", a.Code, slug)
		}
		pagePath := filepath.Join(docsDir, "anomalies", slug+".md")
		body, err := os.ReadFile(pagePath)
		if err != nil {
			t.Errorf("missing docs page for %s at %s: %v", a.Code, pagePath, err)
			continue
		}
		if !strings.Contains(string(body), "{#"+slug+"}") {
			t.Errorf("docs page %s missing mmdoc anchor {#%s}", pagePath, slug)
		}
	}
}
