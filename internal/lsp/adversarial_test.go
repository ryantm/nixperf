package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func TestAdversarialFramingTruncatedAndInvalidHeaders(t *testing.T) {
	badFrames := []struct {
		name string
		raw  string
	}{
		{
			name: "truncated body shorter than Content-Length",
			raw:  "Content-Length: 100\r\n\r\n{\"jsonrpc\":\"2.0\"}",
		},
		{
			name: "zero bytes body when Content-Length is positive",
			raw:  "Content-Length: 42\r\n\r\n",
		},
		{
			name: "EOF mid-header without blank line",
			raw:  "Content-Length: 10",
		},
		{
			name: "negative Content-Length",
			raw:  "Content-Length: -5\r\n\r\n{}",
		},
		{
			name: "non-numeric Content-Length",
			raw:  "Content-Length: notanumber\r\n\r\n{}",
		},
		{
			name: "oversized Content-Length exceeding maxMessageBytes",
			raw:  fmt.Sprintf("Content-Length: %d\r\n\r\n{}", maxMessageBytes+1),
		},
		{
			name: "missing Content-Length header",
			raw:  "Content-Type: application/vscode-jsonrpc; charset=utf-8\r\n\r\n{}",
		},
		{
			name: "malformed header missing colon",
			raw:  "NotAValidHeaderLine\r\n\r\n{}",
		},
	}

	for _, tc := range badFrames {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ReadMessage(bufio.NewReader(strings.NewReader(tc.raw)))
			if err == nil {
				t.Fatalf("expected ReadMessage error for %q, got nil", tc.name)
			}
			// Serve must also exit with an error (not panic or hang).
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			var out bytes.Buffer
			if err := RunStdio(ctx, strings.NewReader(tc.raw), &out); err == nil {
				t.Fatalf("expected Serve error for %q, got nil", tc.name)
			}
		})
	}

	// Clean EOF with stray blank lines returns io.EOF (Serve returns nil).
	t.Run("stray blank lines before valid message", func(t *testing.T) {
		body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`
		raw := fmt.Sprintf("\r\n\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
		got, err := ReadMessage(bufio.NewReader(strings.NewReader(raw)))
		if err != nil {
			t.Fatalf("ReadMessage failed on stray blank lines: %v", err)
		}
		if string(got) != body {
			t.Fatalf("got %q, want %q", string(got), body)
		}
	})

	// Content-Length: 0 triggers JSON-RPC -32700 parse error without crashing Serve.
	t.Run("zero Content-Length sends parse error", func(t *testing.T) {
		raw := "Content-Length: 0\r\n\r\n"
		var out bytes.Buffer
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := RunStdio(ctx, strings.NewReader(raw), &out); err != nil {
			t.Fatalf("Serve failed on Content-Length: 0: %v", err)
		}
		respBytes, err := ReadMessage(bufio.NewReader(&out))
		if err != nil {
			t.Fatalf("expected parse error response, got err: %v", err)
		}
		var errResp rpcErrorResponse
		if err := json.Unmarshal(respBytes, &errResp); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if errResp.Error == nil || errResp.Error.Code != errParseError {
			t.Fatalf("expected error code %d, got %+v", errParseError, errResp)
		}
	})
}

func TestAdversarialEmojiUTF16OffsetAlignment(t *testing.T) {
	// Line 0: `let emoji = "🚀🎉"; in builtins.length (builtins.map (x: x) xs)`
	// `🚀` = 4 UTF-8 bytes, 2 UTF-16 code units
	// `🎉` = 4 UTF-8 bytes, 2 UTF-16 code units
	// Line 1: `# 日本語 🧙‍♂️ comment`
	srcStr := "let emoji = \"🚀🎉\"; in builtins.length (builtins.map (x: x) xs)\n# 日本語 🚀\n"
	src := []byte(srcStr)
	lines := nixparse.NewLineIndex(src)

	// Verify exact UTF-16 column of `builtins.length` after two 4-byte emojis!
	idx := strings.Index(srcStr, "builtins.length")
	if idx < 0 {
		t.Fatal("missing target substring")
	}
	pos := OffsetToPosition(src, lines, idx)
	// Prefix is `let emoji = "` (13) + `🚀` (2 UTF-16) + `🎉` (2 UTF-16) + `"; in ` (6) = 23 UTF-16 units
	// whereas UTF-8 byte offset is 13 + 4 + 4 + 6 = 27!
	if pos.Line != 0 || pos.Character != 23 {
		t.Fatalf("OffsetToPosition(builtins.length) = %+v, want {Line:0 Character:23} (byte idx=%d)", pos, idx)
	}
	roundTrip := PositionToOffset(src, lines, pos)
	if roundTrip != idx {
		t.Fatalf("PositionToOffset round-trip = %d, want %d", roundTrip, idx)
	}

	// Mid-surrogate pair clamping: `🚀` starts at byte 13 (UTF-16 col 13).
	// Asking for UTF-16 col 14 (middle of surrogate pair) must clamp cleanly to byte 13 (rune start).
	midOff := PositionToOffset(src, lines, Position{Line: 0, Character: 14})
	if midOff != 13 {
		t.Fatalf("mid-surrogate offset = %d, want 13", midOff)
	}
	// UTF-16 col 15 must land on `🎉` (byte 17).
	secondEmojiOff := PositionToOffset(src, lines, Position{Line: 0, Character: 15})
	if secondEmojiOff != 17 {
		t.Fatalf("second emoji offset = %d, want 17", secondEmojiOff)
	}

	// End-to-end LSP session: open doc with emojis, check diagnostic UTF-16 range, hover on it, and run incremental edit!
	var inBuf, outBuf bytes.Buffer
	writeRPC := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteMessage(&inBuf, b); err != nil {
			t.Fatal(err)
		}
	}

	uri := "file:///tmp/emoji_test.nix"
	writeRPC(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}})
	writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didOpen",
		"params": map[string]any{
			"textDocument": map[string]any{
				"uri":        uri,
				"languageId": "nix",
				"version":    1,
				"text":       srcStr,
			},
		},
	})
	// Hover right at UTF-16 col 23 (`builtins.length`)
	writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "textDocument/hover",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": 0, "character": 25},
		},
	})
	// Incremental edit replacing `🎉` (UTF-16 cols 15..17) with `🔥`
	writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didChange",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri, "version": 2},
			"contentChanges": []map[string]any{
				{
					"range": map[string]any{
						"start": map[string]any{"line": 0, "character": 15},
						"end":   map[string]any{"line": 0, "character": 17},
					},
					"text": "🔥",
				},
			},
		},
	})
	writeRPC(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "shutdown"})
	writeRPC(map[string]any{"jsonrpc": "2.0", "method": "exit"})

	srv := NewServer(Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Serve(ctx, &inBuf, &outBuf); err != nil {
		t.Fatalf("Serve failed: %v", err)
	}

	// Verify incremental emoji replacement produced valid UTF-8 and preserved surrounding text!
	doc, ok := srv.getDocument(uri)
	if !ok {
		t.Fatalf("document missing after incremental emoji edit")
	}
	if !strings.Contains(doc.Text, `"🚀🔥"`) {
		t.Fatalf("incremental emoji edit corrupted text: %q", doc.Text)
	}

	// Check that publishDiagnostics reported UTF-16 col >= 23 for the post-emoji diagnostic
	br := bufio.NewReader(&outBuf)
	foundHover := false
	foundDiagAfterEmoji := false
	for {
		msg, err := ReadMessage(br)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("ReadMessage output error: %v", err)
		}
		var env map[string]json.RawMessage
		_ = json.Unmarshal(msg, &env)
		if methodRaw, ok := env["method"]; ok && string(methodRaw) == `"textDocument/publishDiagnostics"` {
			var p PublishDiagnosticsParams
			_ = json.Unmarshal(env["params"], &p)
			for _, d := range p.Diagnostics {
				if d.Range.Start.Line == 0 && d.Range.Start.Character == 23 {
					foundDiagAfterEmoji = true
				}
			}
		}
		if idRaw, ok := env["id"]; ok && string(idRaw) == "2" {
			var h Hover
			if err := json.Unmarshal(env["result"], &h); err == nil && h.Contents.Value != "" {
				foundHover = true
			}
		}
	}
	if !foundDiagAfterEmoji {
		t.Errorf("expected diagnostic starting at UTF-16 col 23 after two emojis")
	}
	if !foundHover {
		t.Errorf("expected non-empty hover on post-emoji diagnostic at UTF-16 col 25")
	}
}

func TestAdversarialRapidDidChangeBurst(t *testing.T) {
	pr, pw := io.Pipe()
	var outBuf bytes.Buffer
	srv := NewServer(Options{})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	serveDone := make(chan error, 1)
	go func() {
		serveDone <- srv.Serve(ctx, pr, &outBuf)
	}()

	send := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteMessage(pw, b); err != nil {
			t.Fatalf("WriteMessage failed: %v", err)
		}
	}

	uri := "file:///tmp/burst.nix"
	send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}})
	send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didOpen",
		"params": map[string]any{
			"textDocument": map[string]any{
				"uri":        uri,
				"languageId": "nix",
				"version":    1,
				"text":       "1 + 1",
			},
		},
	})

	// Rapid burst of 40 didChange events alternating syntax errors, incremental edits, and full syncs.
	for v := 2; v <= 41; v++ {
		var text string
		switch v % 4 {
		case 0:
			text = fmt.Sprintf("let x = ; in %d", v) // syntax broken
		case 1:
			text = fmt.Sprintf("builtins.length (builtins.map (x: x + %d) xs)", v)
		case 2:
			text = "" // empty document
		default:
			text = fmt.Sprintf("{ a = %d; b = \"🚀\"; }", v)
		}
		send(map[string]any{
			"jsonrpc": "2.0",
			"method":  "textDocument/didChange",
			"params": map[string]any{
				"textDocument":   map[string]any{"uri": uri, "version": v},
				"contentChanges": []map[string]any{{"text": text}},
			},
		})
	}
	send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "shutdown"})
	send(map[string]any{"jsonrpc": "2.0", "method": "exit"})
	_ = pw.Close()

	if err := <-serveDone; err != nil {
		t.Fatalf("Serve returned error during didChange burst: %v", err)
	}

	doc, ok := srv.getDocument(uri)
	if !ok {
		t.Fatalf("document missing after burst")
	}
	if doc.Version != 41 {
		t.Fatalf("final version = %d, want 41", doc.Version)
	}
	if !strings.Contains(doc.Text, "x + 41") {
		t.Fatalf("unexpected final text: %q", doc.Text)
	}
}

func TestAdversarialOutOfBoundsHoverCodeActionAndPostShutdown(t *testing.T) {
	var inBuf, outBuf bytes.Buffer
	writeRPC := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteMessage(&inBuf, b); err != nil {
			t.Fatal(err)
		}
	}

	emptyURI := "file:///tmp/empty.nix"
	brokenURI := "file:///tmp/broken.nix"
	validURI := "file:///tmp/valid.nix"

	writeRPC(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}})
	writeRPC(map[string]any{"jsonrpc": "2.0", "method": "textDocument/didOpen", "params": map[string]any{
		"textDocument": map[string]any{"uri": emptyURI, "languageId": "nix", "version": 1, "text": ""},
	}})
	writeRPC(map[string]any{"jsonrpc": "2.0", "method": "textDocument/didOpen", "params": map[string]any{
		"textDocument": map[string]any{"uri": brokenURI, "languageId": "nix", "version": 1, "text": "let a = [ 1 2 ; in {{{"},
	}})
	writeRPC(map[string]any{"jsonrpc": "2.0", "method": "textDocument/didOpen", "params": map[string]any{
		"textDocument": map[string]any{"uri": validURI, "languageId": "nix", "version": 1, "text": "builtins.length (builtins.map (x: x + 1) xs)\n"},
	}})

	// Out-of-bounds hovers
	hoverPositions := []struct {
		id  int
		uri string
		pos Position
	}{
		{10, validURI, Position{Line: -10, Character: -5}},
		{11, validURI, Position{Line: 99999, Character: 99999}},
		{12, validURI, Position{Line: 0, Character: 99999}},
		{13, emptyURI, Position{Line: 0, Character: 0}},
		{14, brokenURI, Position{Line: 0, Character: 5}},
		{15, "file:///tmp/never_opened.nix", Position{Line: 0, Character: 0}},
	}
	for _, h := range hoverPositions {
		writeRPC(map[string]any{
			"jsonrpc": "2.0",
			"id":      h.id,
			"method":  "textDocument/hover",
			"params": map[string]any{
				"textDocument": map[string]any{"uri": h.uri},
				"position":     h.pos,
			},
		})
	}

	// CodeActions on empty, syntax-error, unopened, and reversed/out-of-bounds ranges
	codeActionReqs := []struct {
		id  int
		uri string
		rng Range
	}{
		{20, emptyURI, Range{Start: Position{0, 0}, End: Position{0, 0}}},
		{21, brokenURI, Range{Start: Position{0, 0}, End: Position{0, 20}}},
		{22, "file:///tmp/never_opened.nix", Range{Start: Position{0, 0}, End: Position{0, 10}}},
		{23, validURI, Range{Start: Position{500, 500}, End: Position{-1, -1}}},
	}
	for _, ca := range codeActionReqs {
		writeRPC(map[string]any{
			"jsonrpc": "2.0",
			"id":      ca.id,
			"method":  "textDocument/codeAction",
			"params": map[string]any{
				"textDocument": map[string]any{"uri": ca.uri},
				"range":        ca.rng,
				"context":      map[string]any{"diagnostics": []any{}},
			},
		})
	}

	// Unknown method with ID -> -32601; unknown notification -> ignored; malformed JSON -> -32700
	writeRPC(map[string]any{"jsonrpc": "2.0", "id": 30, "method": "textDocument/nonexistent"})
	writeRPC(map[string]any{"jsonrpc": "2.0", "method": "$/cancelRequest", "params": map[string]any{"id": 1}})
	_ = WriteMessage(&inBuf, []byte(`{malformed json`))

	// Shutdown, then post-shutdown requests (MUST all get -32600 InvalidRequest), then exit!
	writeRPC(map[string]any{"jsonrpc": "2.0", "id": 40, "method": "shutdown"})
	writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      41,
		"method":  "textDocument/hover",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": validURI},
			"position":     Position{Line: 0, Character: 1},
		},
	})
	writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      42,
		"method":  "textDocument/codeAction",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": validURI},
			"range":        Range{Start: Position{0, 0}, End: Position{0, 10}},
			"context":      map[string]any{"diagnostics": []any{}},
		},
	})
	writeRPC(map[string]any{"jsonrpc": "2.0", "method": "textDocument/didClose", "params": map[string]any{
		"textDocument": map[string]any{"uri": validURI},
	}})
	writeRPC(map[string]any{"jsonrpc": "2.0", "method": "exit"})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := RunStdio(ctx, &inBuf, &outBuf); err != nil {
		t.Fatalf("RunStdio failed: %v", err)
	}

	// Parse every response and verify expected status codes.
	byID := make(map[string]map[string]json.RawMessage)
	sawParseErr := false
	br := bufio.NewReader(&outBuf)
	for {
		msg, err := ReadMessage(br)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("ReadMessage output failed: %v", err)
		}
		var env map[string]json.RawMessage
		if err := json.Unmarshal(msg, &env); err != nil {
			t.Fatalf("invalid output JSON: %v", err)
		}
		idKey := string(env["id"])
		if idKey == "null" {
			var re rpcError
			_ = json.Unmarshal(env["error"], &re)
			if re.Code == errParseError {
				sawParseErr = true
			}
			continue
		}
		if idKey != "" {
			byID[idKey] = env
		}
	}

	if !sawParseErr {
		t.Errorf("expected -32700 parse error response for malformed JSON")
	}
	// Out-of-bounds hovers 10..15 must succeed without panic or RPC error.
	// Note: PositionToOffset clamps negative/past-line-end positions onto the document bounds,
	// while empty/broken/unopened/past-EOF (ids 11, 13, 14, 15) must return null.
	for _, id := range []string{"10", "11", "12", "13", "14", "15"} {
		env, ok := byID[id]
		if !ok {
			t.Errorf("missing response for hover id=%s", id)
			continue
		}
		if _, hasErr := env["error"]; hasErr {
			t.Errorf("unexpected error for hover id=%s: %s", id, string(env["error"]))
		}
	}
	for _, id := range []string{"11", "13", "14", "15"} {
		if env, ok := byID[id]; ok && string(bytes.TrimSpace(env["result"])) != "null" {
			t.Errorf("expected null hover result for id=%s, got %s", id, string(env["result"]))
		}
	}
	// CodeAction on empty/broken/unopened/out-of-bounds must succeed with empty array
	for _, id := range []string{"20", "21", "22", "23"} {
		env, ok := byID[id]
		if !ok {
			t.Errorf("missing response for codeAction id=%s", id)
			continue
		}
		if _, hasErr := env["error"]; hasErr {
			t.Errorf("unexpected error for codeAction id=%s: %s", id, string(env["error"]))
		}
	}
	// Unknown method 30 -> -32601
	if env, ok := byID["30"]; !ok {
		t.Errorf("missing response for unknown method id=30")
	} else {
		var re rpcError
		_ = json.Unmarshal(env["error"], &re)
		if re.Code != errMethodNotFound {
			t.Errorf("id=30 error code = %d, want %d", re.Code, errMethodNotFound)
		}
	}
	// Post-shutdown requests 41 & 42 -> -32600
	for _, id := range []string{"41", "42"} {
		env, ok := byID[id]
		if !ok {
			t.Errorf("missing response for post-shutdown id=%s", id)
			continue
		}
		var re rpcError
		_ = json.Unmarshal(env["error"], &re)
		if re.Code != errInvalidRequest {
			t.Errorf("post-shutdown id=%s error code = %d, want %d", id, re.Code, errInvalidRequest)
		}
	}
}
