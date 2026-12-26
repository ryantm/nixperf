package graph

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func writeGraphFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
	return full
}

func TestAdversarialSymlinkCycles(t *testing.T) {
	root := t.TempDir()
	writeGraphFile(t, root, "default.nix", `{ a = import ./sub/ok.nix; }`)
	writeGraphFile(t, root, "sub/ok.nix", `42`)

	// 1. Directory symlink cycle: sub/loop -> ..
	if err := os.Symlink("..", filepath.Join(root, "sub", "loop")); err != nil {
		t.Skipf("symlinks not supported: %v", err)
	}
	// 2. Mutual directory symlink cycle: dirA/toB -> ../dirB, dirB/toA -> ../dirA
	if err := os.MkdirAll(filepath.Join(root, "dirA"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "dirB"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink("../dirB", filepath.Join(root, "dirA", "toB"))
	_ = os.Symlink("../dirA", filepath.Join(root, "dirB", "toA"))

	// 3. Self-referencing .nix symlink: self.nix -> self.nix
	_ = os.Symlink("self.nix", filepath.Join(root, "self.nix"))

	// 4. Mutual .nix file symlink cycle: link1.nix <-> link2.nix
	_ = os.Symlink("link2.nix", filepath.Join(root, "link1.nix"))
	_ = os.Symlink("link1.nix", filepath.Join(root, "link2.nix"))

	// 5. Symlink named .nix pointing to a directory
	_ = os.Symlink("sub", filepath.Join(root, "dirlink.nix"))

	rep, err := AnalyzeDir(root, BuildOptions{})
	if err != nil {
		t.Fatalf("AnalyzeDir failed on symlink cycles: %v", err)
	}
	if rep.Graph == nil || rep.Graph.Nodes["default.nix"] == nil || rep.Graph.Nodes["sub/ok.nix"] == nil {
		t.Fatalf("expected valid files default.nix and sub/ok.nix in graph, got nodes=%v", rep.Graph.NodeOrder)
	}
	if _, err := FormatJSON(rep); err != nil {
		t.Fatalf("FormatJSON failed: %v", err)
	}
	_ = FormatLLM(rep)
	_ = FormatMermaid(rep, 20)

	// 6. Root itself is a symlink cycle -> must return clean error, not hang.
	badRoot := filepath.Join(t.TempDir(), "rootloop")
	_ = os.Symlink(badRoot, badRoot)
	if _, err := Build(badRoot, BuildOptions{}); err == nil {
		t.Fatalf("expected error when rootDir is a symlink loop")
	}
}

func TestAdversarialDeepNestedMutualImportCycles(t *testing.T) {
	root := t.TempDir()
	// Classic 3-cycle: a -> b -> c -> a
	writeGraphFile(t, root, "a.nix", `import ./b.nix`)
	writeGraphFile(t, root, "b.nix", `import ./c.nix`)
	writeGraphFile(t, root, "c.nix", `import ./a.nix`)

	// Self-loop: self.nix -> self.nix
	writeGraphFile(t, root, "self.nix", `import ./self.nix`)

	// Deep 25-node nested directory cycle: ring/d0/f.nix -> ring/d1/f.nix -> ... -> ring/d24/f.nix -> ring/d0/f.nix
	const ringSize = 25
	for i := 0; i < ringSize; i++ {
		next := (i + 1) % ringSize
		writeGraphFile(t, root, fmt.Sprintf("ring/d%02d/f.nix", i), fmt.Sprintf("import ../d%02d/f.nix", next))
	}

	// Overlapping SCC with self-loop + 2-cycle + overlay cycle
	writeGraphFile(t, root, "ov1.nix", `final: prev: (import ./ov2.nix final prev) // (import ./ov1.nix final prev)`)
	writeGraphFile(t, root, "ov2.nix", `final: prev: import ./ov1.nix final prev`)

	rep, err := AnalyzeDir(root, BuildOptions{})
	if err != nil {
		t.Fatalf("AnalyzeDir failed on mutual cycles: %v", err)
	}
	// Expect at least 4 distinct SCC cycles: (a,b,c), (self), (ring 25), (ov1,ov2)
	if len(rep.Cycles) < 4 {
		t.Fatalf("expected >= 4 cycles, got %d: %+v", len(rep.Cycles), rep.Cycles)
	}

	found3Cycle := false
	found25Cycle := false
	foundSelf := false
	for _, c := range rep.Cycles {
		if len(c.Nodes) < 2 || c.Nodes[0] != c.Nodes[len(c.Nodes)-1] {
			t.Errorf("cycle walk not closed: %+v", c)
		}
		if c.SCCSize == 3 && c.Length == 3 {
			found3Cycle = true
		}
		if c.SCCSize == ringSize && c.Length == ringSize {
			found25Cycle = true
		}
		if c.SCCSize == 1 && c.Length == 1 && c.Nodes[0] == "self.nix" {
			foundSelf = true
		}
	}
	if !found3Cycle || !found25Cycle || !foundSelf {
		t.Fatalf("missing expected cycles (3=%v, 25=%v, self=%v); got %+v", found3Cycle, found25Cycle, foundSelf, rep.Cycles)
	}

	if _, err := FormatJSON(rep); err != nil {
		t.Fatalf("FormatJSON failed: %v", err)
	}
	llm := FormatLLM(rep)
	if !strings.Contains(llm, "Import cycles") {
		t.Errorf("expected FormatLLM to report import cycles")
	}
	mmd := FormatMermaid(rep, 40)
	if !strings.Contains(mmd, "flowchart LR") {
		t.Errorf("invalid mermaid output: %s", mmd)
	}
}

func TestAdversarialEmptyDirsAndNilSafety(t *testing.T) {
	// 1. Completely empty dir
	emptyDir := t.TempDir()
	rep, err := AnalyzeDir(emptyDir, BuildOptions{})
	if err != nil {
		t.Fatalf("AnalyzeDir on empty dir failed: %v", err)
	}
	if rep.Summary.TotalFiles != 0 || rep.Summary.TotalEdges != 0 {
		t.Fatalf("expected 0 files/edges, got %+v", rep.Summary)
	}
	if _, err := FormatJSON(rep); err != nil {
		t.Fatalf("FormatJSON on empty report failed: %v", err)
	}
	_ = FormatLLM(rep)
	if mmd := FormatMermaid(rep, 10); !strings.Contains(mmd, "flowchart LR") {
		t.Fatalf("unexpected mermaid for empty dir: %s", mmd)
	}

	// 2. Nested empty dirs + non-.nix files only
	nonNixDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(nonNixDir, "a", "b", "c"), 0o755)
	_ = os.WriteFile(filepath.Join(nonNixDir, "README.md"), []byte("# hi\n"), 0o644)
	_ = os.WriteFile(filepath.Join(nonNixDir, "a", "data.json"), []byte(`{}`), 0o644)
	rep2, err := AnalyzeDir(nonNixDir, BuildOptions{})
	if err != nil {
		t.Fatalf("AnalyzeDir on non-nix dir failed: %v", err)
	}
	if rep2.Summary.TotalFiles != 0 {
		t.Fatalf("expected 0 nix files, got %d", rep2.Summary.TotalFiles)
	}

	// 3. Nil graph / nil report formatters must not panic
	nilRep := Analyze(nil)
	if nilRep == nil {
		t.Fatalf("Analyze(nil) returned nil")
	}
	if _, err := FormatJSON(nil); err != nil {
		t.Fatalf("FormatJSON(nil) failed: %v", err)
	}
	_ = FormatLLM(nil)
	_ = FormatMermaid(nil, 0)
}

func TestAdversarialSyntaxErrorNixFiles(t *testing.T) {
	root := t.TempDir()
	writeGraphFile(t, root, "flake.nix", `{ outputs = { self }: { a = import ./broken.nix; b = import ./good.nix; }; }`)
	writeGraphFile(t, root, "good.nix", `{ x = 1; }`)
	writeGraphFile(t, root, "broken.nix", `let x = ; in { a = [ 1 2`)
	writeGraphFile(t, root, "empty.nix", ``)
	writeGraphFile(t, root, "unclosed_str.nix", `"hello ${ world`)
	writeGraphFile(t, root, "binary.nix", "\x00\xff\xfe\xfd{{{]]]")

	rep, err := AnalyzeDir(root, BuildOptions{})
	if err != nil {
		t.Fatalf("AnalyzeDir failed on syntax-error files: %v", err)
	}
	if rep.Summary.TotalFiles != 6 {
		t.Fatalf("expected 6 files, got %d", rep.Summary.TotalFiles)
	}
	if rep.Summary.ParseErrors == 0 {
		t.Fatalf("expected non-zero ParseErrors across broken files")
	}
	if _, err := FormatJSON(rep); err != nil {
		t.Fatalf("FormatJSON failed: %v", err)
	}
	_ = FormatLLM(rep)
	_ = FormatMermaid(rep, 20)
}

func TestAdversarialPathTraversalAndMissingTargets(t *testing.T) {
	parent := t.TempDir()
	// Create a real .nix file OUTSIDE the repo root so we prove traversal cannot escape!
	writeGraphFile(t, parent, "secret.nix", `{ leaked = true; }`)

	root := filepath.Join(parent, "repo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	writeGraphFile(t, root, "default.nix", `{ pkgs ? import <nixpkgs> {} }:
let
  a = import ../../../../etc/passwd;
  b = import /etc/passwd;
  c = import ../secret.nix;
  d = builtins.readDir ../../../../etc;
  e = builtins.readDir ..;
  f = import ./does-not-exist.nix;
  g = pkgs.callPackage ./ghost-dir {};
in {
  imports = [ ./missing-module.nix ../secret.nix /nonexistent/file.nix ];
  ok = import ./local.nix;
}`)
	writeGraphFile(t, root, "local.nix", `123`)

	rep, err := AnalyzeDir(root, BuildOptions{
		Entrypoints: []string{"../secret.nix", "/etc/passwd", "nonexistent.nix", "default.nix"},
	})
	if err != nil {
		t.Fatalf("AnalyzeDir failed: %v", err)
	}
	if rep.Summary.TotalFiles != 2 {
		t.Fatalf("expected exactly 2 in-repo nodes, got %d: %v", rep.Summary.TotalFiles, rep.Graph.NodeOrder)
	}
	for _, n := range rep.Nodes {
		if strings.HasPrefix(n.Path, "..") || strings.Contains(n.Path, "secret.nix") || strings.Contains(n.Path, "passwd") {
			t.Fatalf("path traversal leaked node outside root: %s", n.Path)
		}
	}
	for _, e := range rep.Edges {
		if e.To != "local.nix" {
			t.Fatalf("unexpected edge target (possible traversal or missing target leak): %+v", e)
		}
	}

	// Non-existent rootDir must return clean error
	if _, err := AnalyzeDir(filepath.Join(parent, "no-such-dir-xyz"), BuildOptions{}); err == nil {
		t.Fatalf("expected error for non-existent rootDir")
	}
}

func TestAdversarialConcurrentBuilds(t *testing.T) {
	root := t.TempDir()
	writeGraphFile(t, root, "flake.nix", `{ outputs = { self }: { x = import ./a.nix; }; }`)
	writeGraphFile(t, root, "a.nix", `import ./b.nix`)
	writeGraphFile(t, root, "b.nix", `import ./a.nix`)

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep, err := AnalyzeDir(root, BuildOptions{Workers: 4})
			if err != nil {
				t.Errorf("concurrent AnalyzeDir failed: %v", err)
				return
			}
			if len(rep.Cycles) != 1 {
				t.Errorf("expected 1 cycle, got %d", len(rep.Cycles))
			}
		}()
	}
	wg.Wait()
}
