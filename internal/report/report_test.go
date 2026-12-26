package report

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMarshalJSON(t *testing.T) {
	type sample struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	got, err := MarshalJSON(sample{Name: "nixperf", Count: 3})
	if err != nil {
		t.Fatalf("MarshalJSON failed: %v", err)
	}
	want := "{\n  \"name\": \"nixperf\",\n  \"count\": 3\n}\n"
	if got != want {
		t.Fatalf("MarshalJSON mismatch:\ngot:\n%q\nwant:\n%q", got, want)
	}

	if _, err := MarshalJSON(make(chan int)); err == nil {
		t.Fatalf("expected error marshaling unsupported channel type")
	}
}

func TestPctDelta(t *testing.T) {
	cases := []struct {
		name   string
		before float64
		after  float64
		want   float64
	}{
		{"increase", 100, 150, 50},
		{"decrease", 200, 100, -50},
		{"unchanged", 42, 42, 0},
		{"zero_to_zero", 0, 0, 0},
		{"zero_to_pos", 0, 5, 100},
		{"zero_to_neg", 0, -5, -100},
		{"neg_before_increase", -100, -50, 50},
		{"neg_before_decrease", -100, -150, -50},
		{"nan_before", math.NaN(), 10, 0},
		{"nan_after", 10, math.NaN(), 0},
		{"inf_before", math.Inf(1), 10, 0},
		{"inf_after", 10, math.Inf(-1), 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := PctDelta(tc.before, tc.after)
			if math.Abs(got-tc.want) > 1e-9 {
				t.Errorf("PctDelta(%v, %v) = %v, want %v", tc.before, tc.after, got, tc.want)
			}
		})
	}
}

func TestReadSourceLineAndFirstLine(t *testing.T) {
	dir := t.TempDir()
	fpath := filepath.Join(dir, "sample.nix")
	content := "  let x = 1;  \n\t in x + 2\n" + strings.Repeat("a", 150) + "\n"
	if err := os.WriteFile(fpath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cache := make(map[string][]string)
	if got := ReadSourceLine(cache, fpath, 1); got != "let x = 1;" {
		t.Errorf("line 1 = %q, want %q", got, "let x = 1;")
	}
	if got := ReadSourceLine(cache, fpath, 2); got != "in x + 2" {
		t.Errorf("line 2 = %q, want %q", got, "in x + 2")
	}
	if got := ReadSourceLine(cache, fpath, 0); got != "" {
		t.Errorf("line 0 = %q, want empty", got)
	}
	if got := ReadSourceLine(cache, fpath, 99); got != "" {
		t.Errorf("line 99 = %q, want empty", got)
	}
	if got := ReadSourceLine(cache, "«string»", 1); got != "" {
		t.Errorf("virtual file = %q, want empty", got)
	}
	if got := ReadSourceLine(cache, filepath.Join(dir, "missing.nix"), 1); got != "" {
		t.Errorf("missing file = %q, want empty", got)
	}
	// Missing file should be cached as nil so repeated lookups stay fast.
	if _, cached := cache[filepath.Join(dir, "missing.nix")]; !cached {
		t.Errorf("expected missing file to be cached")
	}
	// Works with nil cache as well.
	if got := ReadSourceLine(nil, fpath, 2); got != "in x + 2" {
		t.Errorf("nil cache line 2 = %q, want %q", got, "in x + 2")
	}

	longLine := ReadSourceLine(cache, fpath, 3)
	if got := TruncateLine(longLine, 120); len(got) != 120 || !strings.HasSuffix(got, "...") {
		t.Errorf("TruncateLine(120) = len %d (%q)", len(got), got)
	}
	if got := TruncateLine("short", 120); got != "short" {
		t.Errorf("TruncateLine(short) = %q", got)
	}
	if got := TruncateLine("abcdef", 3); got != "abc" {
		t.Errorf("TruncateLine(3) = %q", got)
	}

	if got := FirstLine("  hello world \nsecond line"); got != "hello world" {
		t.Errorf("FirstLine multiline = %q", got)
	}
	if got := FirstLine("  single line  "); got != "single line" {
		t.Errorf("FirstLine single = %q", got)
	}
	if got := FirstLine(""); got != "" {
		t.Errorf("FirstLine empty = %q", got)
	}
}

func TestCleanRelPathAndNormalizeFilePath(t *testing.T) {
	relCases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{".", ""},
		{"./", ""},
		{"/", ""},
		{"./a/b/c.nix", "a/b/c.nix"},
		{"././modules//foo.nix", "modules/foo.nix"},
		{"/lib/lists.nix", "lib/lists.nix"},
		{"  a/b/../c.nix  ", "a/c.nix"},
	}
	for _, tc := range relCases {
		if got := CleanRelPath(tc.in); got != tc.want {
			t.Errorf("CleanRelPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	storePath := "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/lists.nix"
	if got := NormalizeFilePath(storePath); got != "<nixpkgs>/lib/lists.nix" {
		t.Errorf("NormalizeFilePath(store) = %q", got)
	}
	if got := NormalizeFilePath(""); got != "<expr>" {
		t.Errorf("NormalizeFilePath(empty) = %q", got)
	}
	if got := NormalizeFilePath("«string»:1:1"); got != "<expr>" {
		t.Errorf("NormalizeFilePath(string) = %q", got)
	}
	if got := NormalizeFilePath("«none»"); got != "«none»" {
		t.Errorf("NormalizeFilePath(internal) = %q", got)
	}
	if got := NormalizeFilePath("/nix/store/short/file.nix"); got != "/nix/store/short/file.nix" {
		t.Errorf("NormalizeFilePath(short store) = %q", got)
	}
	if got := NormalizeFilePath("/repo/./flake.nix"); got != "/repo/flake.nix" {
		t.Errorf("NormalizeFilePath(clean user) = %q", got)
	}

	norm, scope := NormalizeFilePathWithScope("/repo/modules/foo.nix", "/repo")
	if norm != "modules/foo.nix" || scope != "user" {
		t.Errorf("NormalizeFilePathWithScope(user in workdir) = (%q, %q)", norm, scope)
	}
	norm, scope = NormalizeFilePathWithScope("/other/foo.nix", "/repo")
	if norm != "/other/foo.nix" || scope != "user" {
		t.Errorf("NormalizeFilePathWithScope(user outside workdir) = (%q, %q)", norm, scope)
	}
	norm, scope = NormalizeFilePathWithScope(storePath, "/repo")
	if norm != "<nixpkgs>/lib/lists.nix" || scope != "store" {
		t.Errorf("NormalizeFilePathWithScope(store) = (%q, %q)", norm, scope)
	}
	norm, scope = NormalizeFilePathWithScope("«string»", "/repo")
	if norm != "<expr>" || scope != "expr" {
		t.Errorf("NormalizeFilePathWithScope(expr) = (%q, %q)", norm, scope)
	}
	norm, scope = NormalizeFilePathWithScope("«unknown»", "/repo")
	if norm != "«unknown»" || scope != "internal" {
		t.Errorf("NormalizeFilePathWithScope(internal) = (%q, %q)", norm, scope)
	}
}
