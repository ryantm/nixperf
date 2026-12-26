package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseFullConfig(t *testing.T) {
	input := `
# Top-level nixperf configuration
preset = "recommended" # inline comment
min_severity = "warning"
fail_on = "error"
evaluator = "iets"
target = ".#nixosConfigurations.myhost" # hash inside string!
color = "auto"

enable = [
  "PERF001", # quadratic list concat
  "PERF002",
]
disable = ['PERF019', "PERF111",]
exclude = ["vendor/**", "generated/*.nix"]

[[overrides]]
paths = ["tests/**", "*.test.nix"]
disable = ["PERF016", "PERF017"]
min_severity = "error"

[[ overrides ]]
paths = ["tests/critical/**"]
enable = ["PERF017"]
min_severity = "warning"
`
	cfg, err := Parse([]byte(input))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if cfg.Preset != "recommended" {
		t.Errorf("Preset = %q, want recommended", cfg.Preset)
	}
	if cfg.MinSeverity != "warning" {
		t.Errorf("MinSeverity = %q, want warning", cfg.MinSeverity)
	}
	if cfg.FailOn != "error" {
		t.Errorf("FailOn = %q, want error", cfg.FailOn)
	}
	if cfg.Evaluator != "iets" {
		t.Errorf("Evaluator = %q, want iets", cfg.Evaluator)
	}
	if cfg.Target != ".#nixosConfigurations.myhost" {
		t.Errorf("Target = %q, want .#nixosConfigurations.myhost", cfg.Target)
	}
	if cfg.Color != "auto" {
		t.Errorf("Color = %q, want auto", cfg.Color)
	}
	if !reflect.DeepEqual(cfg.Enable, []string{"PERF001", "PERF002"}) {
		t.Errorf("Enable = %v", cfg.Enable)
	}
	if !reflect.DeepEqual(cfg.Disable, []string{"PERF019", "PERF111"}) {
		t.Errorf("Disable = %v", cfg.Disable)
	}
	if !reflect.DeepEqual(cfg.Exclude, []string{"vendor/**", "generated/*.nix"}) {
		t.Errorf("Exclude = %v", cfg.Exclude)
	}
	if len(cfg.Overrides) != 2 {
		t.Fatalf("len(Overrides) = %d, want 2", len(cfg.Overrides))
	}
	if !reflect.DeepEqual(cfg.Overrides[0].Paths, []string{"tests/**", "*.test.nix"}) {
		t.Errorf("Overrides[0].Paths = %v", cfg.Overrides[0].Paths)
	}
	if !reflect.DeepEqual(cfg.Overrides[0].Disable, []string{"PERF016", "PERF017"}) {
		t.Errorf("Overrides[0].Disable = %v", cfg.Overrides[0].Disable)
	}
	if cfg.Overrides[0].MinSeverity != "error" {
		t.Errorf("Overrides[0].MinSeverity = %q", cfg.Overrides[0].MinSeverity)
	}
	if !reflect.DeepEqual(cfg.Overrides[1].Enable, []string{"PERF017"}) {
		t.Errorf("Overrides[1].Enable = %v", cfg.Overrides[1].Enable)
	}
}

func TestParseColorBoolAndEscapesAndBOM(t *testing.T) {
	input := "\xef\xbb\xbfcolor = true\r\ntarget = \"a\\tb\\u0023c\"\r\n[lint]\r\npreset = 'nixos'\r\n"
	cfg, err := Parse([]byte(input))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if cfg.Color != "always" {
		t.Errorf("Color = %q, want always", cfg.Color)
	}
	if cfg.Target != "a\tb#c" {
		t.Errorf("Target = %q, want a\\tb#c", cfg.Target)
	}
	if cfg.Preset != "nixos" {
		t.Errorf("Preset = %q, want nixos", cfg.Preset)
	}

	cfg2, err := Parse([]byte("color = false\n"))
	if err != nil {
		t.Fatalf("Parse bool false failed: %v", err)
	}
	if cfg2.Color != "never" {
		t.Errorf("Color = %q, want never", cfg2.Color)
	}
}

func TestParseErrors(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"unknown key", `bogus = "x"`, "unknown key"},
		{"unknown override key", "[[overrides]]\nbogus = []\n", "unknown key"},
		{"unsupported section", "[unknown]\npreset = \"strict\"\n", "unsupported table"},
		{"unsupported array table", "[[other]]\n", "unsupported table"},
		{"unterminated string", `preset = "strict`, "unterminated"},
		{"unterminated literal", `preset = 'strict`, "unterminated"},
		{"unterminated array", "enable = [\"PERF001\"\n", "unterminated array"},
		{"missing comma in array", `enable = ["PERF001" "PERF002"]`, "expected ',' or ']'"},
		{"string where array expected", `enable = "PERF001"`, "expected '['"},
		{"array where string expected", `preset = ["strict"]`, "expected quoted string"},
		{"trailing garbage", `preset = "strict" extra`, "unexpected trailing"},
		{"missing equals", `preset "strict"`, "expected '='"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.input))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.want)
			}
		})
	}
}

func TestDiscover(t *testing.T) {
	root := t.TempDir()
	// Create outer config OUTSIDE a nested git repo to verify Discover stops at .git!
	outerCfg := filepath.Join(root, "nixperf.toml")
	if err := os.WriteFile(outerCfg, []byte(`preset = "strict"`), 0o644); err != nil {
		t.Fatal(err)
	}

	repoNoCfg := filepath.Join(root, "repo-no-cfg")
	subNoCfg := filepath.Join(repoNoCfg, "a", "b")
	if err := os.MkdirAll(filepath.Join(repoNoCfg, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subNoCfg, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := Discover(subNoCfg); got != "" {
		t.Errorf("Discover escaped .git boundary: got %q, want empty", got)
	}

	// Repo with .nixperf.toml at root, discovered from deep subdir and from a file path.
	repoDotCfg := filepath.Join(root, "repo-dot")
	subDot := filepath.Join(repoDotCfg, "pkgs", "foo")
	if err := os.MkdirAll(filepath.Join(repoDotCfg, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subDot, 0o755); err != nil {
		t.Fatal(err)
	}
	dotCfgPath := filepath.Join(repoDotCfg, ".nixperf.toml")
	if err := os.WriteFile(dotCfgPath, []byte(`preset = "minimal"`), 0o644); err != nil {
		t.Fatal(err)
	}
	nixFile := filepath.Join(subDot, "default.nix")
	if err := os.WriteFile(nixFile, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := Discover(subDot); got != dotCfgPath {
		t.Errorf("Discover(subdir) = %q, want %q", got, dotCfgPath)
	}
	if got := Discover(nixFile); got != dotCfgPath {
		t.Errorf("Discover(file) = %q, want %q", got, dotCfgPath)
	}

	// nixperf.toml takes precedence over .nixperf.toml in the same directory.
	mainCfgPath := filepath.Join(repoDotCfg, "nixperf.toml")
	if err := os.WriteFile(mainCfgPath, []byte(`preset = "nixos"`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Discover(subDot); got != mainCfgPath {
		t.Errorf("Discover precedence = %q, want %q", got, mainCfgPath)
	}

	loaded, err := Load(mainCfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.Preset != "nixos" || loaded.SourcePath != mainCfgPath {
		t.Errorf("Load returned %+v", loaded)
	}
}

func TestMatchGlobAndMatchesOverride(t *testing.T) {
	globCases := []struct {
		pattern string
		path    string
		want    bool
	}{
		{"tests/**", "tests/a.nix", true},
		{"tests/**", "tests/unit/deep/a.nix", true},
		{"tests/**", "src/tests/a.nix", false},
		{"**/tests/**", "tests/a.nix", true},
		{"**/tests/**", "pkgs/foo/tests/unit/a.nix", true},
		{"*.test.nix", "foo.test.nix", true},
		{"*.test.nix", "a/b/foo.test.nix", true},
		{"*.test.nix", "a/b/foo.nix", false},
		{"**/*.test.nix", "foo.test.nix", true},
		{"**/*.test.nix", "x/y/foo.test.nix", true},
		{"./root.nix", "root.nix", true},
		{"./root.nix", "sub/root.nix", false},
		{"pkgs/?/default.nix", "pkgs/a/default.nix", true},
		{"pkgs/?/default.nix", "pkgs/ab/default.nix", false},
		{"hosts/*/configuration.nix", "hosts/box1/configuration.nix", true},
		{"hosts/*/configuration.nix", "hosts/a/b/configuration.nix", false},
	}
	for _, tc := range globCases {
		if got := MatchGlob(tc.pattern, tc.path); got != tc.want {
			t.Errorf("MatchGlob(%q, %q) = %v, want %v", tc.pattern, tc.path, got, tc.want)
		}
	}

	cfg, err := Parse([]byte(`
[[overrides]]
paths = ["tests/**", "*.test.nix"]
disable = ["PERF016", "PERF017"]
min_severity = "error"

[[overrides]]
paths = ["tests/critical/**"]
enable = ["PERF017"]
min_severity = "warning"
`))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	if ov := cfg.MatchesOverride("src/main.nix"); ov != nil {
		t.Errorf("expected nil override for src/main.nix, got %+v", ov)
	}

	ov1 := cfg.MatchesOverride("pkg/foo.test.nix")
	if ov1 == nil {
		t.Fatal("expected match for pkg/foo.test.nix")
	}
	if ov1.MinSeverity != "error" || !reflect.DeepEqual(ov1.Disable, []string{"PERF016", "PERF017"}) {
		t.Errorf("unexpected override for pkg/foo.test.nix: %+v", ov1)
	}

	// Both overrides match tests/critical/x.nix; second re-enables PERF017 and lowers min_severity.
	ov2 := cfg.MatchesOverride("tests/critical/x.nix")
	if ov2 == nil {
		t.Fatal("expected match for tests/critical/x.nix")
	}
	if ov2.MinSeverity != "warning" {
		t.Errorf("merged MinSeverity = %q, want warning", ov2.MinSeverity)
	}
	if !reflect.DeepEqual(ov2.Disable, []string{"PERF016"}) {
		t.Errorf("merged Disable = %v, want [PERF016]", ov2.Disable)
	}
	if !reflect.DeepEqual(ov2.Enable, []string{"PERF017"}) {
		t.Errorf("merged Enable = %v, want [PERF017]", ov2.Enable)
	}
}
