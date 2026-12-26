package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestAdversarialUnknownToolsWrongTypesAndMissingArgs(t *testing.T) {
	srv := NewServer("test")
	ctx := context.Background()

	// 1. Unknown tool & bad tools/call envelopes -> JSON-RPC InvalidParams (-32602)
	envelopeCases := []struct {
		name    string
		payload string
	}{
		{"unknown tool", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"does_not_exist","arguments":{}}}`},
		{"empty tool name", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"","arguments":{}}}`},
		{"missing params", `{"jsonrpc":"2.0","id":3,"method":"tools/call"}`},
		{"malformed params type", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":"not-an-object"}`},
		{"params array", `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":[]}`},
	}
	for _, tc := range envelopeCases {
		t.Run(tc.name, func(t *testing.T) {
			resp := srv.HandleMessage(ctx, []byte(tc.payload))
			if resp == nil || resp.Error == nil || resp.Error.Code != CodeInvalidParams {
				t.Fatalf("expected CodeInvalidParams (%d), got %+v", CodeInvalidParams, resp)
			}
		})
	}

	// 2. Missing required args for EVERY registered tool -> CallToolResult{IsError: true}
	for _, td := range srv.Tools() {
		t.Run("missing_args/"+td.Name, func(t *testing.T) {
			req := fmt.Sprintf(`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":%q,"arguments":{}}}`, td.Name)
			resp := srv.HandleMessage(ctx, []byte(req))
			if resp == nil {
				t.Fatalf("nil response for %s", td.Name)
			}
			ctr := decodeCallResult(t, *resp)
			if !ctr.IsError {
				t.Fatalf("tool %s with empty args should return IsError=true, got %+v", td.Name, ctr)
			}
		})
	}

	// 3. Wrong argument types & invalid enum values across all 8 tools
	wrongArgCases := []struct {
		name string
		tool string
		args string
	}{
		{"lint_code expr is int", "lint_code", `{"expr":12345}`},
		{"lint_code paths is string", "lint_code", `{"paths":"not-a-list"}`},
		{"lint_code bad min_severity", "lint_code", `{"expr":"1","min_severity":"critical"}`},
		{"lint_code unknown enable rule", "lint_code", `{"expr":"1","enable":["PERF99999"]}`},
		{"lint_code unknown disable rule", "lint_code", `{"expr":"1","disable":["NO_SUCH_RULE"]}`},
		{"lint_code bad format", "lint_code", `{"expr":"1","format":"xml"}`},
		{"superopt_expr wrong expr type", "superopt_expr", `{"expr":["bad"]}`},
		{"superopt_expr invalid target", "superopt_expr", `{"expr":"1 + 2","target":"wasm"}`},
		{"superopt_expr invalid format", "superopt_expr", `{"expr":"1 + 2","format":"yaml"}`},
		{"profile_eval wrong runs type", "profile_eval", `{"expr":"1","runs":"three"}`},
		{"profile_eval bad evaluator", "profile_eval", `{"expr":"1","evaluator":"python"}`},
		{"profile_eval bad profile_mode", "profile_eval", `{"expr":"1","profile_mode":"gpu"}`},
		{"complexity_sweep wrong sizes type", "complexity_sweep", `{"expr":"n: n","sizes":"10,20"}`},
		{"complexity_sweep negative size", "complexity_sweep", `{"expr":"n: n","sizes":[-5,10,20]}`},
		{"complexity_sweep bad evaluator", "complexity_sweep", `{"expr":"n: n","evaluator":"bogus"}`},
		{"complexity_hunt wrong file type", "complexity_hunt", `{"file":999}`},
		{"complexity_hunt zero size", "complexity_hunt", `{"file":"/tmp/x.nix","sizes":[0,10,20]}`},
		{"complexity_hunt bad evaluator", "complexity_hunt", `{"file":"/tmp/x.nix","evaluator":"bogus"}`},
		{"duel_evaluators wrong strict type", "duel_evaluators", `{"expr":"1","strict":"yes"}`},
		{"repo_graph wrong path type", "repo_graph", `{"path":123}`},
		{"repo_graph wrong max_nodes type", "repo_graph", `{"path":".","max_nodes":"many"}`},
		{"lookup_rule wrong query type", "lookup_rule", `{"query":{"nested":true}}`},
		{"lookup_rule bad format", "lookup_rule", `{"query":"PERF001","format":"csv"}`},
		{"static_cost wrong expr type", "static_cost", `{"expr":123}`},
		{"static_cost bad format", "static_cost", `{"expr":"1 + 1","format":"xml"}`},
		{"drv_closure bad evaluator", "drv_closure", `{"expr":"1","evaluator":"python"}`},
		{"drv_closure negative bloat_kb", "drv_closure", `{"drv_paths":["/tmp/x.drv"],"bloat_kb":-1}`},
		{"drv_closure bad format", "drv_closure", `{"drv_paths":["/tmp/x.drv"],"format":"csv"}`},
		{"structural_refactor wrong paths type", "structural_refactor", `{"paths":"not-array"}`},
		{"structural_refactor bad format", "structural_refactor", `{"expr":"1 + 1","format":"html"}`},
		{"arguments is JSON array", "lint_code", `[1,2,3]`},
		{"arguments is JSON string", "lookup_rule", `"PERF001"`},
	}

	for _, tc := range wrongArgCases {
		t.Run(tc.name, func(t *testing.T) {
			req := fmt.Sprintf(`{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, tc.tool, tc.args)
			resp := srv.HandleMessage(ctx, []byte(req))
			if resp == nil {
				t.Fatalf("nil response")
			}
			ctr := decodeCallResult(t, *resp)
			if !ctr.IsError {
				t.Fatalf("expected IsError=true for %s, got %+v", tc.name, ctr)
			}
		})
	}
}

func TestAdversarialMalformedLinesAndOversizedInput(t *testing.T) {
	// Build an oversized >256 KiB valid Nix expression to verify no 64 KiB scanner truncation!
	bigElems := strings.Repeat("1 ", 140_000) // ~280 KiB
	bigExpr := "[ " + bigElems + "]"
	bigReqObj := map[string]any{
		"jsonrpc": "2.0",
		"id":      100,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "lint_code",
			"arguments": map[string]any{"expr": bigExpr, "format": "json"},
		},
	}
	bigReqBytes, err := json.Marshal(bigReqObj)
	if err != nil {
		t.Fatal(err)
	}
	if len(bigReqBytes) < 256*1024 {
		t.Fatalf("expected oversized payload >= 256 KiB, got %d", len(bigReqBytes))
	}

	lines := []string{
		"",
		"   \t   ",
		"{truncated json",
		"[]",
		"42",
		"\x00\xff\xfe",
		`{"jsonrpc":"1.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":""}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled"}`,
		`{"jsonrpc":"2.0","id":null,"method":"ping"}`,
		string(bigReqBytes),
		`{"jsonrpc":"2.0","id":101,"method":"ping"}`,
	}

	resps := runSession(t, lines...)
	// Verify recovery: we must receive valid responses for id=100 (oversized) and id=101 (final ping)!
	foundBig := false
	foundFinalPing := false
	for _, r := range resps {
		if string(r.ID) == "100" {
			foundBig = true
			ctr := decodeCallResult(t, r)
			if ctr.IsError {
				t.Errorf("oversized lint_code returned error: %+v", ctr)
			}
		}
		if string(r.ID) == "101" && r.Error == nil {
			foundFinalPing = true
		}
	}
	if !foundBig {
		t.Errorf("missing response for oversized >256 KiB request (id=100)")
	}
	if !foundFinalPing {
		t.Errorf("server failed to recover and answer final ping (id=101) after malformed lines")
	}
}

func TestAdversarialNonexistentFilePaths(t *testing.T) {
	srv := NewServer("test")
	ctx := context.Background()
	ghost := "/nonexistent/nixperf/adversarial/ghost_file_99999.nix"

	staticTools := []struct {
		tool string
		args string
	}{
		{"lint_code", fmt.Sprintf(`{"paths":[%q]}`, ghost)},
		{"superopt_expr", fmt.Sprintf(`{"paths":[%q]}`, ghost)},
		{"repo_graph", fmt.Sprintf(`{"path":%q}`, ghost)},
		{"static_cost", fmt.Sprintf(`{"paths":[%q]}`, ghost)},
		{"drv_closure", fmt.Sprintf(`{"drv_paths":[%q]}`, ghost)},
		{"structural_refactor", fmt.Sprintf(`{"paths":[%q]}`, ghost)},
	}
	for _, tc := range staticTools {
		t.Run(tc.tool, func(t *testing.T) {
			req := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, tc.tool, tc.args)
			resp := srv.HandleMessage(ctx, []byte(req))
			ctr := decodeCallResult(t, *resp)
			if !ctr.IsError {
				t.Fatalf("expected IsError=true for nonexistent path on %s, got %+v", tc.tool, ctr)
			}
		})
	}

	// Evaluator-backed tools (guarded by LookPath for CI sandbox safety)
	if _, err := exec.LookPath("nix"); err == nil {
		evalErrorTools := []struct {
			tool string
			args string
		}{
			{"complexity_sweep", fmt.Sprintf(`{"file":%q}`, ghost)},
			{"complexity_hunt", fmt.Sprintf(`{"file":%q}`, ghost)},
		}
		for _, tc := range evalErrorTools {
			t.Run(tc.tool, func(t *testing.T) {
				req := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, tc.tool, tc.args)
				resp := srv.HandleMessage(ctx, []byte(req))
				ctr := decodeCallResult(t, *resp)
				if !ctr.IsError {
					t.Fatalf("expected IsError=true for nonexistent path on %s, got %+v", tc.tool, ctr)
				}
			})
		}

		// profile_eval and duel_evaluators report non-zero Nix exit codes cleanly inside their report (or IsError=true) without panicking.
		evalReportTools := []struct {
			tool string
			args string
		}{
			{"profile_eval", fmt.Sprintf(`{"file":%q}`, ghost)},
			{"duel_evaluators", fmt.Sprintf(`{"file":%q}`, ghost)},
		}
		for _, tc := range evalReportTools {
			t.Run(tc.tool, func(t *testing.T) {
				req := fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, tc.tool, tc.args)
				resp := srv.HandleMessage(ctx, []byte(req))
				ctr := decodeCallResult(t, *resp)
				if len(ctr.Content) == 0 || (!ctr.IsError && !strings.Contains(ctr.Content[0].Text, "code `1`") && !strings.Contains(ctr.Content[0].Text, "code 1")) {
					t.Fatalf("expected error or non-zero exit report for nonexistent path on %s, got %+v", tc.tool, ctr)
				}
			})
		}
	}
}

func TestAdversarialContextCancellationMidStream(t *testing.T) {
	// 1. Pre-cancelled context must return context.Canceled immediately.
	t.Run("pre-cancelled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var out bytes.Buffer
		err := RunStdio(ctx, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), &out)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})

	// 2. Context cancelled mid-stream while Serve is blocked waiting on an idle io.Pipe!
	t.Run("cancel while blocked waiting on idle pipe", func(t *testing.T) {
		pr, pw := io.Pipe()
		defer pw.Close()
		var out bytes.Buffer
		ctx, cancel := context.WithCancel(context.Background())

		done := make(chan error, 1)
		go func() {
			done <- RunStdio(ctx, pr, &out)
		}()

		// Send one valid ping first, wait briefly, then cancel ctx without closing pw.
		_, _ = io.WriteString(pw, `{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n")
		time.Sleep(30 * time.Millisecond)
		cancel()

		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled on idle pipe cancel, got %v", err)
			}
		case <-time.After(1 * time.Second):
			_ = pw.Close()
			<-done
			t.Fatalf("Serve hung on idle io.Pipe after context cancellation (did not unblock ReadBytes)")
		}
	})
}
