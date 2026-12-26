package graph

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeTestFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
}

func TestBuildAndAnalyzeSyntheticRepo(t *testing.T) {
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{
		"flake.nix": `{
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  inputs.extra.url = "github:example/extra";

  outputs = { self, nixpkgs, extra }:
    let
      pkgs = import nixpkgs {
        system = "x86_64-linux";
        overlays = [ (import ./overlays/ov1.nix) ];
      };
    in {
      nixosConfigurations.foo = nixpkgs.lib.nixosSystem {
        modules = [
          ./hosts/foo.nix
          ./modules/dynamic.nix
        ];
      };
      packages.x86_64-linux = import ./pkgs { inherit pkgs; };
      data = import ./data/loader.nix;
      dup = import ./extra/nixpkgs_dup.nix;
    };
}
`,
		"flake.lock": `{
  "root": "root",
  "nodes": {
    "root": {
      "inputs": {
        "nixpkgs": "nixpkgs",
        "extra": "extra"
      }
    },
    "nixpkgs": {
      "locked": {
        "type": "github",
        "owner": "NixOS",
        "repo": "nixpkgs",
        "rev": "1111111111111111111111111111111111111111"
      }
    },
    "extra": {
      "inputs": {
        "nixpkgs": "nixpkgs_2"
      },
      "locked": {
        "type": "github",
        "owner": "example",
        "repo": "extra",
        "rev": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
      }
    },
    "nixpkgs_2": {
      "locked": {
        "type": "github",
        "owner": "NixOS",
        "repo": "nixpkgs",
        "rev": "2222222222222222222222222222222222222222"
      }
    }
  }
}
`,
		"hosts/foo.nix": `{ config, pkgs, lib, ... }: {
  imports = [
    ../modules/bar.nix
    ../modules/dirmod
  ];
  networking.hostName = "foo";
}
`,
		"modules/bar.nix": `{ pkgs, lib, ... }:
let
  cfgData = builtins.fromJSON (builtins.readFile ./data.json);
  helper = import ../lib/shared.nix { inherit pkgs; };
  mytool = pkgs.callPackage ../pkgs/mytool { };
in {
  environment.systemPackages = [ mytool ];
  services.demo.extra = helper.mkVal cfgData;
}
`,
		"modules/dirmod/default.nix": `{ pkgs, lib, ... }:
let
  helper = import ../../lib/shared.nix { inherit pkgs; };
in {
  environment.variables.DEMO = helper.mkVal "ok";
}
`,
		"modules/dynamic.nix": `{ lib, ... }: {
  imports = builtins.attrValues (builtins.mapAttrs (n: _: ./dirmod) (builtins.readDir ./dirmod));
}
`,
		"lib/shared.nix": `{ pkgs }: {
  mkVal = x: builtins.toString x;
  id = x: x;
}
`,
		"pkgs/default.nix": `{ pkgs }:
pkgs.lib.filesystem.packagesFromDirectoryRecursive {
  callPackage = pkgs.callPackage;
  directory = ./all;
}
`,
		"pkgs/all/hello.nix": `{ stdenv }: stdenv.mkDerivation { pname = "hello"; version = "1.0"; }
`,
		"pkgs/all/nested/package.nix": `{ stdenv }: stdenv.mkDerivation { pname = "nested"; version = "1.0"; }
`,
		"pkgs/all/nested/helper.nix": `{ x = 1; }
`,
		"pkgs/mytool/default.nix": `{ pkgs }: pkgs.writeShellApplication { name = "mytool"; text = "echo hi"; }
`,
		"overlays/ov1.nix": `final: prev:
let
  ov2 = import ./ov2.nix;
in (prev.extend ov2) // { foo = 1; }
`,
		"overlays/ov2.nix": `final: prev:
let
  ov3 = import ./ov3.nix;
in (prev.appendOverlays [ ov3 ]) // { bar = 2; }
`,
		"overlays/ov3.nix": `_final: prev: {
  baz = prev.hello;
}
`,
		"data/loader.nix": `builtins.fromJSON (builtins.readFile ./items.json)
`,
		"extra/nixpkgs_dup.nix": `let
  pkgs = import <nixpkgs> { };
in pkgs.hello
`,
		"orphan/unused.nix": `{ lib }: { unused = true; }
`,
	})

	rep, err := AnalyzeDir(dir, BuildOptions{Workers: 4})
	if err != nil {
		t.Fatalf("AnalyzeDir failed: %v", err)
	}

	// 1. Entrypoints & summary
	if !rep.HasClearEntrypoints {
		t.Fatalf("expected HasClearEntrypoints=true")
	}
	if !slices.Equal(rep.Entrypoints, []string{"flake.nix"}) {
		t.Fatalf("unexpected entrypoints: %v", rep.Entrypoints)
	}
	if rep.Summary.ParseErrors != 0 {
		t.Fatalf("expected 0 parse errors, got %d", rep.Summary.ParseErrors)
	}

	// 2. Node classifications
	wantKinds := map[string]NodeKind{
		"flake.nix":                   NodeFlake,
		"hosts/foo.nix":               NodeNixOSModule,
		"modules/bar.nix":             NodeNixOSModule,
		"modules/dirmod/default.nix":  NodeNixOSModule,
		"overlays/ov1.nix":            NodeOverlay,
		"overlays/ov2.nix":            NodeOverlay,
		"overlays/ov3.nix":            NodeOverlay,
		"pkgs/all/hello.nix":          NodePackage,
		"pkgs/all/nested/package.nix": NodePackage,
		"pkgs/mytool/default.nix":     NodePackage,
		"lib/shared.nix":              NodeLib,
		"data/loader.nix":             NodeDataLoader,
	}
	for path, want := range wantKinds {
		n := rep.Graph.Nodes[path]
		if n == nil {
			t.Fatalf("missing node %s", path)
		}
		if n.Kind != want {
			t.Errorf("node %s: got kind %q, want %q", path, n.Kind, want)
		}
	}

	// 3. Edge extraction (dir resolution, callPackage, packagesFromDirectoryRecursive, module imports)
	hasEdge := func(from, to string, kind EdgeKind) bool {
		for _, e := range rep.Edges {
			if e.From == from && e.To == to && (kind == "" || e.Kind == kind) {
				return true
			}
		}
		return false
	}
	for _, tc := range []struct {
		from, to string
		kind     EdgeKind
	}{
		{"flake.nix", "hosts/foo.nix", EdgeModuleImport},
		{"hosts/foo.nix", "modules/bar.nix", EdgeModuleImport},
		{"hosts/foo.nix", "modules/dirmod/default.nix", EdgeModuleImport},
		{"modules/bar.nix", "pkgs/mytool/default.nix", EdgeCallPackage},
		{"modules/bar.nix", "lib/shared.nix", EdgeImportParam},
		{"modules/dirmod/default.nix", "lib/shared.nix", EdgeImportParam},
		{"pkgs/default.nix", "pkgs/all/hello.nix", EdgeDirLoad},
		{"pkgs/default.nix", "pkgs/all/nested/package.nix", EdgeDirLoad},
		{"flake.nix", "overlays/ov1.nix", EdgeOverlay},
	} {
		if !hasEdge(tc.from, tc.to, tc.kind) {
			t.Errorf("expected edge %s -> %s (%s)", tc.from, tc.to, tc.kind)
		}
	}
	// packagesFromDirectoryRecursive should pick package.nix and NOT directly import sibling helper.nix.
	if hasEdge("pkgs/default.nix", "pkgs/all/nested/helper.nix", EdgeDirLoad) {
		t.Errorf("packagesFromDirectoryRecursive should stop at nested/package.nix and not link nested/helper.nix")
	}

	// 4. Blame chains (shortest BFS from flake.nix to heavy nodes)
	findBlame := func(target string) *BlameChain {
		for i := range rep.BlameChains {
			if rep.BlameChains[i].Target == target {
				return &rep.BlameChains[i]
			}
		}
		return nil
	}
	barChain := findBlame("modules/bar.nix")
	if barChain == nil {
		t.Fatalf("expected blame chain for modules/bar.nix")
	}
	wantBarChain := []string{"flake.nix", "hosts/foo.nix", "modules/bar.nix"}
	if !slices.Equal(barChain.Chain, wantBarChain) {
		t.Errorf("modules/bar.nix chain: got %v, want %v", barChain.Chain, wantBarChain)
	}
	dynChain := findBlame("modules/dynamic.nix")
	if dynChain == nil {
		t.Fatalf("expected blame chain for modules/dynamic.nix (eager I/O in imports)")
	}
	if !rep.Graph.Nodes["modules/dynamic.nix"].Metrics.EagerIOInImports {
		t.Errorf("expected EagerIOInImports=true on modules/dynamic.nix")
	}

	// 5. Diamond parameterized import detection
	foundDiamond := false
	for _, d := range rep.Diamonds {
		if d.Target == "lib/shared.nix" {
			foundDiamond = true
			if !d.IsDiamond || d.TotalCalls != 2 || len(d.Callers) != 2 {
				t.Errorf("unexpected diamond for lib/shared.nix: %+v", d)
			}
		}
	}
	if !foundDiamond {
		t.Errorf("expected diamond import for lib/shared.nix, got %+v", rep.Diamonds)
	}

	// 6. Duplicate Nixpkgs fixpoints (both direct imports and flake.lock)
	if !rep.NixpkgsFixpoints.HasDuplicate {
		t.Errorf("expected NixpkgsFixpoints.HasDuplicate=true")
	}
	if rep.NixpkgsFixpoints.DistinctFiles != 2 {
		t.Errorf("expected 2 distinct files importing nixpkgs, got %d (%+v)", rep.NixpkgsFixpoints.DistinctFiles, rep.NixpkgsFixpoints.Sites)
	}
	if len(rep.NixpkgsFixpoints.LockDuplicates) != 1 || rep.NixpkgsFixpoints.LockDuplicates[0].DirectInput != "extra" {
		t.Errorf("expected 1 flake.lock duplicate for extra, got %+v", rep.NixpkgsFixpoints.LockDuplicates)
	}

	// 7. Overlay chain depth (flake.nix -> ov1 -> ov2 -> ov3)
	if rep.MaxOverlayDepth < 3 {
		t.Errorf("expected MaxOverlayDepth >= 3, got %d (chains: %+v)", rep.MaxOverlayDepth, rep.OverlayChains)
	}

	// 8. Orphans (orphan/unused.nix and pkgs/all/nested/helper.nix)
	if !slices.Contains(rep.Orphans, "orphan/unused.nix") {
		t.Errorf("expected orphan/unused.nix in Orphans, got %v", rep.Orphans)
	}

	// 9. Formatters
	llm := FormatLLM(rep)
	for _, sub := range []string{
		"# Nix Whole-Program Dependency Graph Report",
		"flake.nix -> hosts/foo.nix -> modules/bar.nix",
		"lib/shared.nix",
		"orphan/unused.nix",
		"Actionable Refactor Steps",
	} {
		if !strings.Contains(llm, sub) {
			t.Errorf("FormatLLM missing expected substring %q\nOutput:\n%s", sub, llm)
		}
	}

	jsonOut, err := FormatJSON(rep)
	if err != nil {
		t.Fatalf("FormatJSON failed: %v", err)
	}
	var roundTrip map[string]any
	if err := json.Unmarshal([]byte(jsonOut), &roundTrip); err != nil {
		t.Fatalf("FormatJSON produced invalid JSON: %v", err)
	}

	mmd := FormatMermaid(rep, 10)
	if !strings.HasPrefix(mmd, "flowchart LR\n") {
		t.Errorf("FormatMermaid must start with flowchart LR, got:\n%s", mmd)
	}
	if !strings.Contains(mmd, "Showing top 10 of") {
		t.Errorf("FormatMermaid should indicate truncation when maxNodes < total nodes:\n%s", mmd)
	}
	if !strings.Contains(mmd, "classDef hot") {
		t.Errorf("FormatMermaid missing hot style class:\n%s", mmd)
	}
}

func TestCycleDetectionAndReadDirSelfExclusion(t *testing.T) {
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{
		"default.nix": `{
  a = import ./a.nix;
  x = import ./x.nix;
  s = import ./self.nix;
  d = import ./scan;
  p = import ./pkgsrc;
}
`,
		"a.nix":    `import ./b.nix`,
		"b.nix":    `import ./a.nix`,
		"x.nix":    `import ./y.nix`,
		"y.nix":    `import ./z.nix`,
		"z.nix":    `import ./x.nix`,
		"self.nix": `import ./self.nix`,
		// readDir ./. inside default.nix must NOT produce a false self-cycle.
		"scan/default.nix": `builtins.readDir ./.`,
		"scan/child.nix":   `{ ok = true; }`,
		// src = ./. / source = ./. inside default.nix must NOT produce a false self-cycle.
		"pkgsrc/default.nix": `{ stdenv }: stdenv.mkDerivation { pname = "p"; src = ./.; }`,
	})

	rep, err := AnalyzeDir(dir, BuildOptions{})
	if err != nil {
		t.Fatalf("AnalyzeDir failed: %v", err)
	}

	if len(rep.Cycles) != 3 {
		t.Fatalf("expected 3 cycles (a<->b, x->y->z->x, self->self), got %d: %+v", len(rep.Cycles), rep.Cycles)
	}
	for _, c := range rep.Cycles {
		if slices.Contains(c.Nodes, "scan/default.nix") {
			t.Errorf("false self-cycle detected for scan/default.nix doing readDir ./.: %+v", c)
		}
		if slices.Contains(c.Nodes, "pkgsrc/default.nix") {
			t.Errorf("false self-cycle detected for pkgsrc/default.nix doing src = ./.: %+v", c)
		}
	}

	// Verify scan/default.nix -> scan/child.nix edge exists.
	foundChild := false
	for _, e := range rep.Edges {
		if e.From == "scan/default.nix" && e.To == "scan/child.nix" && e.Kind == EdgeDirLoad {
			foundChild = true
		}
	}
	if !foundChild {
		t.Errorf("expected readDir edge scan/default.nix -> scan/child.nix")
	}

	// Verify Mermaid highlights cycle nodes.
	mmd := FormatMermaid(rep, 40)
	if !strings.Contains(mmd, " cycle\n") {
		t.Errorf("expected cycle class in Mermaid output:\n%s", mmd)
	}
}

func TestNoClearEntrypointsSkipsOrphans(t *testing.T) {
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{
		"alpha.nix": `{ x = 1; }`,
		"beta.nix":  `{ y = 2; }`,
	})

	rep, err := AnalyzeDir(dir, BuildOptions{})
	if err != nil {
		t.Fatalf("AnalyzeDir failed: %v", err)
	}
	if rep.HasClearEntrypoints {
		t.Errorf("expected HasClearEntrypoints=false when no standard entrypoints exist")
	}
	if len(rep.Orphans) != 0 {
		t.Errorf("expected 0 orphans without clear entrypoints, got %v", rep.Orphans)
	}
}

func TestRealNixfilesIntegration(t *testing.T) {
	const nixfilesDir = "/home/ryantm/p/nixfiles"
	if st, err := os.Stat(nixfilesDir); err != nil || !st.IsDir() {
		t.Skipf("skipping real nixfiles integration test: %s not present", nixfilesDir)
	}

	rep, err := AnalyzeDir(nixfilesDir, BuildOptions{})
	if err != nil {
		t.Fatalf("AnalyzeDir(%s) failed: %v", nixfilesDir, err)
	}

	if rep.Summary.TotalFiles < 30 {
		t.Fatalf("expected >= 30 .nix files in nixfiles, got %d", rep.Summary.TotalFiles)
	}
	if rep.Summary.ParseErrors != 0 {
		t.Errorf("expected 0 parse errors in nixfiles, got %d", rep.Summary.ParseErrors)
	}
	if len(rep.Cycles) != 0 {
		t.Errorf("expected 0 cycles in real nixfiles repo, got %+v", rep.Cycles)
	}
	if !slices.Contains(rep.Entrypoints, "flake.nix") {
		t.Errorf("expected flake.nix as entrypoint, got %v", rep.Entrypoints)
	}
	if rep.Summary.TotalEdges < 30 {
		t.Errorf("expected >= 30 edges in nixfiles, got %d", rep.Summary.TotalEdges)
	}

	// Validate real classifications.
	if n := rep.Graph.Nodes["flake.nix"]; n == nil || n.Kind != NodeFlake {
		t.Errorf("expected flake.nix to be NodeFlake, got %+v", n)
	}
	if n := rep.Graph.Nodes["packages/no-rdp-overlay.nix"]; n != nil && n.Kind != NodeOverlay {
		t.Errorf("expected packages/no-rdp-overlay.nix to be NodeOverlay, got %s", n.Kind)
	}
	if n := rep.Graph.Nodes["packages/replit-desktop.nix"]; n != nil && n.Kind != NodePackage {
		t.Errorf("expected packages/replit-desktop.nix to be NodePackage, got %s", n.Kind)
	}
	if n := rep.Graph.Nodes["systems/replit2.nix"]; n != nil && n.Kind != NodeNixOSModule {
		t.Errorf("expected systems/replit2.nix to be NodeNixOSModule, got %s", n.Kind)
	}

	// Validate real blame chains reach known heavy modules (emudhra.nix, fleet.nix, nixarchy-desktop.nix).
	blameTargets := make(map[string]BlameChain)
	for _, bc := range rep.BlameChains {
		blameTargets[bc.Target] = bc
	}
	for _, expected := range []string{"modules/emudhra.nix", "modules/fleet.nix", "systems/nixarchy-desktop.nix"} {
		if rep.Graph.Nodes[expected] == nil {
			continue
		}
		bc, ok := blameTargets[expected]
		if !ok {
			t.Errorf("expected blame chain for real heavy node %s", expected)
			continue
		}
		if len(bc.Chain) < 2 || bc.Chain[0] != "flake.nix" {
			t.Errorf("unexpected blame chain for %s: %v", expected, bc.Chain)
		}
	}

	// Validate all 3 formatters on real repo.
	llm := FormatLLM(rep)
	if !strings.Contains(llm, "flake.nix") {
		t.Errorf("FormatLLM output missing flake.nix")
	}
	jsonOut, err := FormatJSON(rep)
	if err != nil {
		t.Fatalf("FormatJSON failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(jsonOut), &parsed); err != nil {
		t.Fatalf("FormatJSON invalid JSON: %v", err)
	}
	mmd := FormatMermaid(rep, 25)
	if !strings.HasPrefix(mmd, "flowchart LR\n") {
		t.Errorf("FormatMermaid missing flowchart LR header")
	}

	t.Logf("nixfiles graph summary: %d files, %d edges, %d heavy nodes, %d blame chains, %d diamonds, %d nixpkgs sites (%d flake.lock dups), %d cycles, max overlay depth %d, %d orphans (%.1f ms)\n%s",
		rep.Summary.TotalFiles, rep.Summary.TotalEdges, rep.Summary.HeavyNodes,
		len(rep.BlameChains), len(rep.Diamonds), rep.NixpkgsFixpoints.TotalSites,
		len(rep.NixpkgsFixpoints.LockDuplicates), len(rep.Cycles), rep.MaxOverlayDepth,
		len(rep.Orphans), rep.DurationMs, llm)
}
