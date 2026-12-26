package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runSession(t *testing.T, lines ...string) []Response {
	t.Helper()
	input := strings.Join(lines, "\n") + "\n"
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := RunStdio(ctx, strings.NewReader(input), &out); err != nil {
		t.Fatalf("RunStdio returned error: %v", err)
	}

	rawLines := strings.Split(strings.TrimSpace(out.String()), "\n")
	var resps []Response
	for _, rl := range rawLines {
		rl = strings.TrimSpace(rl)
		if rl == "" {
			continue
		}
		var r Response
		if err := json.Unmarshal([]byte(rl), &r); err != nil {
			t.Fatalf("failed to unmarshal response line %q: %v", rl, err)
		}
		resps = append(resps, r)
	}
	return resps
}

func decodeCallResult(t *testing.T, resp Response) CallToolResult {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("unexpected RPC error: code=%d msg=%s", resp.Error.Code, resp.Error.Message)
	}
	raw, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var ctr CallToolResult
	if err := json.Unmarshal(raw, &ctr); err != nil {
		t.Fatalf("unmarshal CallToolResult: %v (raw=%s)", err, string(raw))
	}
	return ctr
}

func TestProtocolLifecycleAndErrors(t *testing.T) {
	resps := runSession(t,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"nonexistent/method"}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"no_such_tool","arguments":{}}}`,
		`{this is malformed json`,
		`{"jsonrpc":"1.0","id":6,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":7,"method":"ping"}`,
	)

	// Notification produces no response, so 9 input lines -> 8 responses.
	if len(resps) != 8 {
		t.Fatalf("expected 8 responses, got %d: %+v", len(resps), resps)
	}

	// 1. initialize
	if string(resps[0].ID) != "1" || resps[0].Error != nil {
		t.Fatalf("bad initialize response: %+v", resps[0])
	}
	initMap, ok := resps[0].Result.(map[string]any)
	if !ok {
		t.Fatalf("initialize result not object: %T", resps[0].Result)
	}
	if initMap["protocolVersion"] != ProtocolVersion {
		t.Errorf("protocolVersion = %v, want %s", initMap["protocolVersion"], ProtocolVersion)
	}
	serverInfo, _ := initMap["serverInfo"].(map[string]any)
	if serverInfo["name"] != ServerName {
		t.Errorf("serverInfo.name = %v, want %s", serverInfo["name"], ServerName)
	}
	caps, _ := initMap["capabilities"].(map[string]any)
	if _, hasTools := caps["tools"]; !hasTools {
		t.Errorf("capabilities missing tools key: %+v", caps)
	}

	// 2. ping
	if string(resps[1].ID) != "2" || resps[1].Error != nil {
		t.Fatalf("bad ping response: %+v", resps[1])
	}

	// 3. tools/list
	if string(resps[2].ID) != "3" || resps[2].Error != nil {
		t.Fatalf("bad tools/list response: %+v", resps[2])
	}
	rawTools, _ := json.Marshal(resps[2].Result)
	var listRes struct {
		Tools []ToolDefinition `json:"tools"`
	}
	if err := json.Unmarshal(rawTools, &listRes); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	expectedTools := []string{
		"lint_code",
		"superopt_expr",
		"profile_eval",
		"complexity_sweep",
		"complexity_hunt",
		"duel_evaluators",
		"repo_graph",
		"lookup_rule",
		"static_cost",
		"drv_closure",
		"structural_refactor",
	}
	if len(listRes.Tools) != len(expectedTools) {
		t.Fatalf("expected %d tools, got %d", len(expectedTools), len(listRes.Tools))
	}
	seen := make(map[string]bool)
	for _, td := range listRes.Tools {
		seen[td.Name] = true
		if td.Description == "" {
			t.Errorf("tool %s has empty description", td.Name)
		}
		if td.InputSchema["type"] != "object" {
			t.Errorf("tool %s inputSchema.type = %v, want object", td.Name, td.InputSchema["type"])
		}
		if _, hasProps := td.InputSchema["properties"]; !hasProps {
			t.Errorf("tool %s inputSchema missing properties", td.Name)
		}
	}
	for _, want := range expectedTools {
		if !seen[want] {
			t.Errorf("missing expected tool %q in tools/list", want)
		}
	}

	// 4. unknown method
	if resps[3].Error == nil || resps[3].Error.Code != CodeMethodNotFound {
		t.Errorf("expected MethodNotFound (-32601), got %+v", resps[3])
	}

	// 5. unknown tool
	if resps[4].Error == nil || resps[4].Error.Code != CodeInvalidParams {
		t.Errorf("expected InvalidParams (-32602) for unknown tool, got %+v", resps[4])
	}

	// 6. malformed JSON recovery
	if resps[5].Error == nil || resps[5].Error.Code != CodeParseError {
		t.Errorf("expected ParseError (-32700), got %+v", resps[5])
	}

	// 7. invalid JSON-RPC version
	if resps[6].Error == nil || resps[6].Error.Code != CodeInvalidRequest {
		t.Errorf("expected InvalidRequest (-32600), got %+v", resps[6])
	}

	// 8. server recovered and processed final ping
	if string(resps[7].ID) != "7" || resps[7].Error != nil {
		t.Errorf("server failed to recover after malformed JSON: %+v", resps[7])
	}
}

func TestToolLintCode(t *testing.T) {
	// Inline expression with PERF001 quadratic list concat in foldl'
	badExpr := `xs: builtins.foldl' (acc: x: acc ++ [ (x + 1) ]) [] xs`
	req1, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "lint_code",
			"arguments": map[string]any{
				"expr":        badExpr,
				"fix_dry_run": true,
				"format":      "llm",
			},
		},
	})
	req2, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "lint_code",
			"arguments": map[string]any{
				"expr":   badExpr,
				"enable": []string{"PERF001"},
				"format": "json",
			},
		},
	})
	req3, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "lint_code",
			"arguments": map[string]any{},
		},
	})

	resps := runSession(t, string(req1), string(req2), string(req3))
	if len(resps) != 3 {
		t.Fatalf("expected 3 responses, got %d", len(resps))
	}

	ctr1 := decodeCallResult(t, resps[0])
	if ctr1.IsError {
		t.Fatalf("lint_code llm failed: %+v", ctr1)
	}
	if len(ctr1.Content) == 0 || !strings.Contains(ctr1.Content[0].Text, "PERF001") && !strings.Contains(ctr1.Content[0].Text, "diff") {
		t.Errorf("expected PERF001 or diff in llm output, got: %s", ctr1.Content[0].Text)
	}

	ctr2 := decodeCallResult(t, resps[1])
	if ctr2.IsError {
		t.Fatalf("lint_code json failed: %+v", ctr2)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(ctr2.Content[0].Text), &parsed); err != nil {
		t.Fatalf("lint_code json output not valid JSON: %v", err)
	}

	ctr3 := decodeCallResult(t, resps[2])
	if !ctr3.IsError {
		t.Errorf("expected isError=true when neither expr nor paths provided")
	}
}

func TestToolSuperoptExpr(t *testing.T) {
	req1, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "superopt_expr",
			"arguments": map[string]any{
				"expr":    "builtins.length (builtins.map f xs)",
				"target":  "nix",
				"explain": true,
				"format":  "llm",
			},
		},
	})
	req2, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "superopt_expr",
			"arguments": map[string]any{
				"expr":   "builtins.length (builtins.map f xs)",
				"target": "iets",
				"format": "json",
			},
		},
	})

	resps := runSession(t, string(req1), string(req2))
	if len(resps) != 2 {
		t.Fatalf("expected 2 responses, got %d", len(resps))
	}

	ctr1 := decodeCallResult(t, resps[0])
	if ctr1.IsError {
		t.Fatalf("superopt_expr llm failed: %+v", ctr1)
	}
	if !strings.Contains(ctr1.Content[0].Text, "builtins.length xs") {
		t.Errorf("expected superoptimized `builtins.length xs`, got: %s", ctr1.Content[0].Text)
	}

	ctr2 := decodeCallResult(t, resps[1])
	if ctr2.IsError {
		t.Fatalf("superopt_expr json failed: %+v", ctr2)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(ctr2.Content[0].Text), &parsed); err != nil {
		t.Fatalf("superopt_expr json output not valid JSON: %v", err)
	}
	if parsed["target"] != "iets" {
		t.Errorf("expected target=iets in JSON report, got %v", parsed["target"])
	}
}

func TestToolRepoGraph(t *testing.T) {
	tmp := t.TempDir()
	flake := `{
  outputs = { self, nixpkgs }: {
    default = import ./mod.nix;
  };
}
`
	mod := `{ lib ? {} }: { value = 42; }`
	if err := os.WriteFile(filepath.Join(tmp, "flake.nix"), []byte(flake), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "mod.nix"), []byte(mod), 0o644); err != nil {
		t.Fatal(err)
	}

	makeReq := func(id int, format string) string {
		b, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  "tools/call",
			"params": map[string]any{
				"name": "repo_graph",
				"arguments": map[string]any{
					"path":      tmp,
					"format":    format,
					"max_nodes": 10,
				},
			},
		})
		return string(b)
	}

	resps := runSession(t, makeReq(1, "llm"), makeReq(2, "json"), makeReq(3, "mermaid"))
	if len(resps) != 3 {
		t.Fatalf("expected 3 responses, got %d", len(resps))
	}

	ctrLLM := decodeCallResult(t, resps[0])
	if ctrLLM.IsError || !strings.Contains(ctrLLM.Content[0].Text, "flake.nix") {
		t.Fatalf("unexpected repo_graph llm result: %+v", ctrLLM)
	}

	ctrJSON := decodeCallResult(t, resps[1])
	if ctrJSON.IsError {
		t.Fatalf("repo_graph json error: %+v", ctrJSON)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(ctrJSON.Content[0].Text), &parsed); err != nil {
		t.Fatalf("repo_graph json invalid: %v", err)
	}

	ctrMermaid := decodeCallResult(t, resps[2])
	if ctrMermaid.IsError || !strings.HasPrefix(ctrMermaid.Content[0].Text, "flowchart LR") {
		t.Fatalf("unexpected repo_graph mermaid result: %+v", ctrMermaid)
	}
}

func TestToolLookupRule(t *testing.T) {
	makeReq := func(id int, query, format string) string {
		b, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  "tools/call",
			"params": map[string]any{
				"name": "lookup_rule",
				"arguments": map[string]any{
					"query":  query,
					"format": format,
				},
			},
		})
		return string(b)
	}

	resps := runSession(t,
		makeReq(1, "PERF001", "llm"),
		makeReq(2, "quadratic-list-concat", "json"),
		makeReq(3, "all", "llm"),
		makeReq(4, "DOES_NOT_EXIST_9999", "llm"),
	)
	if len(resps) != 4 {
		t.Fatalf("expected 4 responses, got %d", len(resps))
	}

	ctr1 := decodeCallResult(t, resps[0])
	if ctr1.IsError || !strings.Contains(ctr1.Content[0].Text, "PERF001") {
		t.Fatalf("lookup_rule PERF001 failed: %+v", ctr1)
	}

	ctr2 := decodeCallResult(t, resps[1])
	if ctr2.IsError || !strings.Contains(ctr2.Content[0].Text, "PERF001") {
		t.Fatalf("lookup_rule slug failed: %+v", ctr2)
	}

	ctr3 := decodeCallResult(t, resps[2])
	if ctr3.IsError || !strings.Contains(ctr3.Content[0].Text, "PERF001") {
		t.Fatalf("lookup_rule all failed: %+v", ctr3)
	}

	ctr4 := decodeCallResult(t, resps[3])
	if !ctr4.IsError {
		t.Errorf("expected isError=true for unknown rule query")
	}
}

func TestLiveProfileAndComplexityTools(t *testing.T) {
	if _, err := exec.LookPath("nix"); err != nil {
		t.Skip("nix binary not available; skipping live profile_eval test")
	}
	if _, err := exec.LookPath("nix-instantiate"); err != nil {
		t.Skip("nix-instantiate binary not available; skipping live complexity_sweep test")
	}

	profReq, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "profile_eval",
			"arguments": map[string]any{
				"expr":      "builtins.length (builtins.genList (x: x) 100)",
				"evaluator": "nix",
				"runs":      1,
				"format":    "json",
			},
		},
	})
	compReq, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "complexity_sweep",
			"arguments": map[string]any{
				"expr":      "n: builtins.foldl' (acc: x: acc ++ [ x ]) [] (builtins.genList (i: i) n)",
				"evaluator": "nix",
				"sizes":     []int{10, 20, 40},
				"format":    "json",
			},
		},
	})

	resps := runSession(t, string(profReq), string(compReq))
	if len(resps) != 2 {
		t.Fatalf("expected 2 responses, got %d", len(resps))
	}

	ctrProf := decodeCallResult(t, resps[0])
	if ctrProf.IsError {
		t.Fatalf("live profile_eval failed: %s", ctrProf.Content[0].Text)
	}
	var profJSON map[string]any
	if err := json.Unmarshal([]byte(ctrProf.Content[0].Text), &profJSON); err != nil {
		t.Fatalf("profile_eval output invalid JSON: %v", err)
	}

	ctrComp := decodeCallResult(t, resps[1])
	if ctrComp.IsError {
		t.Fatalf("live complexity_sweep failed: %s", ctrComp.Content[0].Text)
	}
	var compJSON map[string]any
	if err := json.Unmarshal([]byte(ctrComp.Content[0].Text), &compJSON); err != nil {
		t.Fatalf("complexity_sweep output invalid JSON: %v", err)
	}
	if hasSup, _ := compJSON["has_superlinear"].(bool); !hasSup {
		t.Errorf("expected quadratic foldl' to report has_superlinear=true, got %v", compJSON["has_superlinear"])
	}
}

func TestToolWave8StaticCostClosureAndRefactor(t *testing.T) {
	// 1. static_cost (inline expr + json)
	costLLMReq, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "static_cost",
			"arguments": map[string]any{
				"expr":   "xs: builtins.foldl' (acc: x: acc ++ [ x ]) [] xs",
				"format": "llm",
			},
		},
	})
	costJSONReq, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "static_cost",
			"arguments": map[string]any{
				"expr":   "xs: builtins.foldl' (acc: x: acc ++ [ x ]) [] xs",
				"format": "json",
			},
		},
	})

	// 2. drv_closure (offline synthetic .drv file + blast radius + json/mermaid/html)
	tmp := t.TempDir()
	drvPath := filepath.Join(tmp, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-app-1.0.drv")
	bigVal := strings.Repeat("x", 2048)
	drvContent := `Derive([("out","/nix/store/11111111111111111111111111111111-app-1.0","","")],[],["/nix/store/44444444444444444444444444444444-my-src"],"x86_64-linux","/bin/sh",["-c","echo hi"],[("bigScript","` + bigVal + `"),("name","app-1.0")])`
	if err := os.WriteFile(drvPath, []byte(drvContent), 0o644); err != nil {
		t.Fatal(err)
	}
	closureReq, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "drv_closure",
			"arguments": map[string]any{
				"drv_paths":    []string{drvPath},
				"blast_radius": []string{"my-src"},
				"bloat_kb":     1,
				"format":       "json",
			},
		},
	})
	closureMermaidReq, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "drv_closure",
			"arguments": map[string]any{
				"drv_paths": []string{drvPath},
				"format":    "mermaid",
			},
		},
	})

	// 3. structural_refactor (must be strictly dry-run & never mutate .nix or flake.nix)
	refFile := filepath.Join(tmp, "hoist.nix")
	refSrc := "lib: xs: builtins.map (x: lib.strings.toUpper (lib.strings.trim x)) xs\n"
	if err := os.WriteFile(refFile, []byte(refSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	flakeNix := filepath.Join(tmp, "flake.nix")
	flakeSrc := "{ inputs.nixpkgs.url = \"github:NixOS/nixpkgs\"; outputs = _: {}; }\n"
	if err := os.WriteFile(flakeNix, []byte(flakeSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	flakeLock := filepath.Join(tmp, "flake.lock")
	lockSrc := `{
  "version": 7,
  "root": "root",
  "nodes": {
    "root": { "inputs": { "nixpkgs": "nixpkgs", "other": "other" } },
    "nixpkgs": { "locked": { "type": "github", "owner": "NixOS", "repo": "nixpkgs", "rev": "1111111111111111111111111111111111111111", "lastModified": 1700000000 } },
    "other": { "inputs": { "nixpkgs": "nixpkgs_2" }, "locked": { "type": "github", "owner": "foo", "repo": "bar", "rev": "2222222222222222222222222222222222222222", "lastModified": 1700000000 } },
    "nixpkgs_2": { "locked": { "type": "github", "owner": "NixOS", "repo": "nixpkgs", "rev": "3333333333333333333333333333333333333333", "lastModified": 1690000000 } }
  }
}`
	if err := os.WriteFile(flakeLock, []byte(lockSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	refactorReq, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "structural_refactor",
			"arguments": map[string]any{
				"paths":       []string{tmp},
				"flake_audit": true,
				"format":      "json",
			},
		},
	})

	resps := runSession(t, string(costLLMReq), string(costJSONReq), string(closureReq), string(closureMermaidReq), string(refactorReq))
	if len(resps) != 5 {
		t.Fatalf("expected 5 responses, got %d", len(resps))
	}

	ctrCostLLM := decodeCallResult(t, resps[0])
	if ctrCostLLM.IsError || !strings.Contains(ctrCostLLM.Content[0].Text, "quadratic_fold") {
		t.Fatalf("unexpected static_cost llm result: %+v", ctrCostLLM)
	}
	ctrCostJSON := decodeCallResult(t, resps[1])
	if ctrCostJSON.IsError {
		t.Fatalf("static_cost json failed: %+v", ctrCostJSON)
	}
	var costObj map[string]any
	if err := json.Unmarshal([]byte(ctrCostJSON.Content[0].Text), &costObj); err != nil {
		t.Fatalf("static_cost json invalid: %v", err)
	}

	ctrClosure := decodeCallResult(t, resps[2])
	if ctrClosure.IsError {
		t.Fatalf("drv_closure json failed: %+v", ctrClosure)
	}
	var closureObj map[string]any
	if err := json.Unmarshal([]byte(ctrClosure.Content[0].Text), &closureObj); err != nil {
		t.Fatalf("drv_closure json invalid: %v", err)
	}
	if closureObj["simulation"] == nil {
		t.Errorf("expected simulation in drv_closure JSON output")
	}

	ctrMermaid := decodeCallResult(t, resps[3])
	if ctrMermaid.IsError || !strings.HasPrefix(ctrMermaid.Content[0].Text, "flowchart LR") {
		t.Fatalf("unexpected drv_closure mermaid result: %+v", ctrMermaid)
	}

	ctrRef := decodeCallResult(t, resps[4])
	if ctrRef.IsError {
		t.Fatalf("structural_refactor failed: %+v", ctrRef)
	}
	var refObj map[string]any
	if err := json.Unmarshal([]byte(ctrRef.Content[0].Text), &refObj); err != nil {
		t.Fatalf("structural_refactor json invalid: %v", err)
	}
	if applied, _ := refObj["applied"].(bool); applied {
		t.Errorf("structural_refactor MCP tool must NEVER apply edits (applied=true)")
	}
	if refObj["flake_audits"] == nil {
		t.Errorf("expected advisory flake_audits in structural_refactor JSON")
	}
	// Verify disk files untouched.
	if got, _ := os.ReadFile(refFile); string(got) != refSrc {
		t.Errorf("structural_refactor mutated hoist.nix on disk")
	}
	if got, _ := os.ReadFile(flakeNix); string(got) != flakeSrc {
		t.Errorf("structural_refactor mutated flake.nix on disk")
	}
}
