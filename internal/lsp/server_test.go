package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ryantm/nixperf/internal/lint"
	"github.com/ryantm/nixperf/internal/nixparse"
)

func TestUTF16PositionConversion(t *testing.T) {
	// Line 0: "# 🚀 café 中 = 1\r\n"
	// UTF-8 byte lengths:
	//   '#' (1, u16=1), ' ' (1, u16=1), '🚀' (4, u16=2), ' ' (1, u16=1),
	//   'c'(1,1), 'a'(1,1), 'f'(1,1), 'é'(2,1), ' '(1,1), '中'(3,1), ' '(1,1), '='(1,1), ' '(1,1), '1'(1,1)
	// Line 1: "x = builtins.elem k (builtins.attrNames s)\n"
	src := []byte("# 🚀 café 中 = 1\r\nx = builtins.elem k (builtins.attrNames s)\n")
	lines := nixparse.NewLineIndex(src)

	// Offset of 'c' in "café": '#' (1) + ' ' (1) + '🚀' (4) + ' ' (1) = byte 7
	// UTF-16 col: 1 + 1 + 2 + 1 = 5
	cOff := bytes.Index(src, []byte("café"))
	if cOff != 7 {
		t.Fatalf("unexpected byte offset for café: %d", cOff)
	}
	pos := OffsetToPosition(src, lines, cOff)
	if pos.Line != 0 || pos.Character != 5 {
		t.Fatalf("OffsetToPosition(café) = %+v, want {Line:0 Character:5}", pos)
	}
	if back := PositionToOffset(src, lines, pos); back != cOff {
		t.Fatalf("PositionToOffset round-trip = %d, want %d", back, cOff)
	}

	// Mid-surrogate pair inside 🚀 (UTF-16 col 3, where 🚀 occupies cols 2..4) clamps to start of 🚀 (byte 2).
	midSurrogate := PositionToOffset(src, lines, Position{Line: 0, Character: 3})
	if midSurrogate != 2 {
		t.Fatalf("mid-surrogate offset = %d, want 2", midSurrogate)
	}

	// Offset of '=' on line 0:
	// UTF-16 cols: '#'1 ' '2 '🚀'4 ' '5 'c'6 'a'7 'f'8 'é'9 ' '10 '中'11 ' '12 -> '=' is at UTF-16 char 12
	eqOff := bytes.IndexByte(src, '=')
	eqPos := OffsetToPosition(src, lines, eqOff)
	if eqPos.Line != 0 || eqPos.Character != 12 {
		t.Fatalf("OffsetToPosition('=') = %+v, want {Line:0 Character:12}", eqPos)
	}
	if back := PositionToOffset(src, lines, eqPos); back != eqOff {
		t.Fatalf("PositionToOffset('=') = %d, want %d", back, eqOff)
	}

	// LineCol <-> Position round-trip.
	lc := lines.LineCol(eqOff)
	if got := LineColToPosition(src, lines, lc); got != eqPos {
		t.Fatalf("LineColToPosition(%+v) = %+v, want %+v", lc, got, eqPos)
	}
	if gotLC := PositionToLineCol(src, lines, eqPos); gotLC != lc {
		t.Fatalf("PositionToLineCol(%+v) = %+v, want %+v", eqPos, gotLC, lc)
	}

	// Line 1: after CRLF
	elemOff := bytes.Index(src, []byte("builtins.elem"))
	elemPos := OffsetToPosition(src, lines, elemOff)
	if elemPos.Line != 1 || elemPos.Character != 4 {
		t.Fatalf("OffsetToPosition(builtins.elem) = %+v, want {Line:1 Character:4}", elemPos)
	}
	if back := PositionToOffset(src, lines, elemPos); back != elemOff {
		t.Fatalf("PositionToOffset(builtins.elem) = %d, want %d", back, elemOff)
	}

	// URIToPath percent decoding.
	if p := URIToPath("file:///tmp/my%20nix/test.nix"); p != "/tmp/my nix/test.nix" {
		t.Fatalf("URIToPath = %q, want %q", p, "/tmp/my nix/test.nix")
	}
}

type lspTestClient struct {
	t      *testing.T
	w      io.Writer
	r      *bufio.Reader
	nextID int
}

func (c *lspTestClient) sendRequest(method string, params any) int {
	c.t.Helper()
	c.nextID++
	id := c.nextID
	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		c.t.Fatalf("marshal request %s: %v", method, err)
	}
	if err := WriteMessage(c.w, raw); err != nil {
		c.t.Fatalf("write request %s: %v", method, err)
	}
	return id
}

func (c *lspTestClient) sendNotification(method string, params any) {
	c.t.Helper()
	msg := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		c.t.Fatalf("marshal notification %s: %v", method, err)
	}
	if err := WriteMessage(c.w, raw); err != nil {
		c.t.Fatalf("write notification %s: %v", method, err)
	}
}

type rawLSPMessage struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method,omitempty"`
	Params  json.RawMessage  `json:"params,omitempty"`
	Result  json.RawMessage  `json:"result,omitempty"`
	Error   *rpcError        `json:"error,omitempty"`
}

func (c *lspTestClient) readMsg() rawLSPMessage {
	c.t.Helper()
	body, err := ReadMessage(c.r)
	if err != nil {
		c.t.Fatalf("ReadMessage failed: %v", err)
	}
	var m rawLSPMessage
	if err := json.Unmarshal(body, &m); err != nil {
		c.t.Fatalf("unmarshal server message %q: %v", string(body), err)
	}
	if m.JSONRPC != "2.0" {
		c.t.Fatalf("unexpected jsonrpc version: %q", m.JSONRPC)
	}
	return m
}

// applyLSPTextEdits applies LSP TextEdits (using UTF-16 ranges) to text.
func applyLSPTextEdits(text string, edits []TextEdit) string {
	src := []byte(text)
	lines := nixparse.NewLineIndex(src)
	type byteEdit struct {
		start int
		end   int
		text  string
	}
	bedits := make([]byteEdit, len(edits))
	for i, e := range edits {
		sp := RangeToSpan(src, lines, e.Range)
		bedits[i] = byteEdit{start: sp.Start, end: sp.End, text: e.NewText}
	}
	// Apply from end to start so earlier offsets remain valid.
	for i := 0; i < len(bedits); i++ {
		for j := i + 1; j < len(bedits); j++ {
			if bedits[j].start > bedits[i].start {
				bedits[i], bedits[j] = bedits[j], bedits[i]
			}
		}
	}
	out := src
	for _, be := range bedits {
		next := make([]byte, 0, len(out)-(be.end-be.start)+len(be.text))
		next = append(next, out[:be.start]...)
		next = append(next, []byte(be.text)...)
		next = append(next, out[be.end:]...)
		out = next
	}
	return string(out)
}

func TestLSPEndToEndWireProtocol(t *testing.T) {
	clientR, serverW := io.Pipe()
	serverR, clientW := io.Pipe()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- RunStdio(ctx, serverR, serverW)
	}()

	client := &lspTestClient{
		t: t,
		w: clientW,
		r: bufio.NewReader(clientR),
	}

	// 1. initialize
	initID := client.sendRequest("initialize", map[string]any{
		"processId": nil,
		"rootUri":   "file:///workspace",
	})
	initResp := client.readMsg()
	if initResp.Error != nil {
		t.Fatalf("initialize error: %+v", initResp.Error)
	}
	if initResp.ID == nil || string(*initResp.ID) != "1" || initID != 1 {
		t.Fatalf("initialize id mismatch: got %v", initResp.ID)
	}
	var initRes InitializeResult
	if err := json.Unmarshal(initResp.Result, &initRes); err != nil {
		t.Fatalf("unmarshal initialize result: %v", err)
	}
	if initRes.Capabilities.TextDocumentSync.Change != TextDocumentSyncKindFull {
		t.Fatalf("expected textDocumentSync.change=1 (Full), got %d", initRes.Capabilities.TextDocumentSync.Change)
	}
	if !initRes.Capabilities.HoverProvider {
		t.Fatalf("expected hoverProvider=true")
	}
	if initRes.Capabilities.CodeActionProvider == nil {
		t.Fatalf("expected codeActionProvider to be advertised")
	}
	kinds := strings.Join(initRes.Capabilities.CodeActionProvider.CodeActionKinds, ",")
	if !strings.Contains(kinds, CodeActionKindQuickFix) || !strings.Contains(kinds, CodeActionKindRefactorRewrite) {
		t.Fatalf("unexpected codeActionKinds: %q", kinds)
	}

	// 2. initialized
	client.sendNotification("initialized", map[string]any{})

	// 3. didOpen with multi-byte Unicode (4-byte emoji 🚀 + 2-byte é) BEFORE diagnosed expression!
	// Also include a second expression to test E-Graph rewrite action.
	uri := "file:///workspace/sample.nix"
	// Line 0: "{ lib, xs, s, k }:\n"
	// Line 1: "let\n"
	// Line 2: "  # 🚀 café prefix\n"
	// Line 3: "  ok = /* 🚀 café */ builtins.elem k (builtins.attrNames s);\n"
	// Line 4: "  count = builtins.length (builtins.map (x: x + 1) (lib.reverseList xs));\n"
	// Line 5: "in { inherit ok count; }\n"
	initialText := strings.Join([]string{
		"{ lib, xs, s, k }:",
		"let",
		"  # 🚀 café prefix",
		"  ok = /* 🚀 café */ builtins.elem k (builtins.attrNames s);",
		"  count = builtins.length (builtins.map (x: x + 1) (lib.reverseList xs));",
		"in { inherit ok count; }",
		"",
	}, "\n")

	startOpen := time.Now()
	client.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{
			URI:        uri,
			LanguageID: "nix",
			Version:    1,
			Text:       initialText,
		},
	})

	diagMsg := client.readMsg()
	openElapsed := time.Since(startOpen)
	if diagMsg.Method != "textDocument/publishDiagnostics" {
		t.Fatalf("expected textDocument/publishDiagnostics, got %q", diagMsg.Method)
	}
	var pub PublishDiagnosticsParams
	if err := json.Unmarshal(diagMsg.Params, &pub); err != nil {
		t.Fatalf("unmarshal publishDiagnostics: %v", err)
	}
	if pub.URI != uri {
		t.Fatalf("diagnostics URI = %q, want %q", pub.URI, uri)
	}
	if len(pub.Diagnostics) == 0 {
		t.Fatalf("expected diagnostics for sample.nix, got 0")
	}
	t.Logf("didOpen -> publishDiagnostics completed in %s with %d diagnostic(s)", openElapsed, len(pub.Diagnostics))

	// Locate PERF009 diagnostic on line 3 and verify exact UTF-16 Character offset!
	// Line 3: "  ok = /* 🚀 café */ builtins.elem k (builtins.attrNames s);"
	// Prefix before "builtins.elem": "  ok = /* 🚀 café */ "
	// Count UTF-16 code units:
	//   "  ok = /* " = 10
	//   "🚀"         = 2 (4 UTF-8 bytes, 2 UTF-16 code units!)
	//   " café */ "  = 9 (' ', 'c', 'a', 'f', 'é', ' ', '*', '/', ' ')
	// Total UTF-16 start character = 21! (Whereas UTF-8 byte column would be 24!)
	var perf009 *LSPDiagnostic
	for i := range pub.Diagnostics {
		d := &pub.Diagnostics[i]
		if d.Source != "nixperf" {
			t.Fatalf("diagnostic source = %q, want %q", d.Source, "nixperf")
		}
		if d.CodeDescription == nil || d.CodeDescription.Href != lint.RuleDocURL(d.Code) {
			t.Fatalf("diagnostic %s codeDescription = %+v, want href %q", d.Code, d.CodeDescription, lint.RuleDocURL(d.Code))
		}
		if d.Code == "PERF009" {
			perf009 = d
		}
	}
	if perf009 == nil {
		t.Fatalf("expected PERF009 diagnostic in %+v", pub.Diagnostics)
	}
	if perf009.Range.Start.Line != 3 || perf009.Range.Start.Character != 21 {
		t.Fatalf("PERF009 UTF-16 start = %+v, want {Line:3 Character:21}", perf009.Range.Start)
	}
	if perf009.Severity != DiagnosticSeverityWarning {
		t.Fatalf("PERF009 severity = %d, want %d (Warning)", perf009.Severity, DiagnosticSeverityWarning)
	}

	// 4. textDocument/hover on the PERF009 span (using UTF-16 column 25 inside "builtins.elem").
	client.sendRequest("textDocument/hover", TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     Position{Line: 3, Character: 25},
	})
	hoverResp := client.readMsg()
	if hoverResp.Error != nil {
		t.Fatalf("hover error: %+v", hoverResp.Error)
	}
	var hover Hover
	if err := json.Unmarshal(hoverResp.Result, &hover); err != nil {
		t.Fatalf("unmarshal hover: %v", err)
	}
	if hover.Contents.Kind != "markdown" {
		t.Fatalf("hover kind = %q, want markdown", hover.Contents.Kind)
	}
	for _, want := range []string{
		"PERF009",
		"attr-names-elem-lookup",
		"Nix",
		"iets",
		"```nix",
		lint.RuleDocURL("PERF009"),
	} {
		if !strings.Contains(hover.Contents.Value, want) {
			t.Errorf("hover markdown missing %q:\n%s", want, hover.Contents.Value)
		}
	}

	// Hover outside any diagnostic should return JSON null.
	client.sendRequest("textDocument/hover", TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     Position{Line: 0, Character: 0},
	})
	emptyHoverResp := client.readMsg()
	if emptyHoverResp.Error != nil {
		t.Fatalf("empty hover error: %+v", emptyHoverResp.Error)
	}
	if strings.TrimSpace(string(emptyHoverResp.Result)) != "null" {
		t.Fatalf("expected null hover outside diagnostics, got %s", string(emptyHoverResp.Result))
	}

	// 5. textDocument/codeAction on line 3 (PERF009 quickfix + E-Graph rewrite).
	client.sendRequest("textDocument/codeAction", CodeActionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Range:        Range{Start: Position{Line: 3, Character: 25}, End: Position{Line: 3, Character: 25}},
		Context:      CodeActionContext{Diagnostics: []LSPDiagnostic{*perf009}},
	})
	caResp1 := client.readMsg()
	if caResp1.Error != nil {
		t.Fatalf("codeAction line 3 error: %+v", caResp1.Error)
	}
	var actions1 []CodeAction
	if err := json.Unmarshal(caResp1.Result, &actions1); err != nil {
		t.Fatalf("unmarshal codeAction line 3: %v", err)
	}
	var quickfixAction *CodeAction
	var rewriteAction1 *CodeAction
	for i := range actions1 {
		a := &actions1[i]
		if a.Kind == CodeActionKindQuickFix && quickfixAction == nil {
			quickfixAction = a
		}
		if a.Kind == CodeActionKindRefactorRewrite && rewriteAction1 == nil {
			rewriteAction1 = a
		}
	}
	if quickfixAction == nil {
		t.Fatalf("expected quickfix CodeAction on line 3, got %+v", actions1)
	}
	if !quickfixAction.IsPreferred {
		t.Fatalf("expected quickfix action to have isPreferred=true")
	}
	if quickfixAction.Edit == nil || len(quickfixAction.Edit.Changes[uri]) == 0 {
		t.Fatalf("expected quickfix WorkspaceEdit with TextEdits, got %+v", quickfixAction.Edit)
	}

	// 6. textDocument/codeAction on line 4 for E-Graph multi-step refactor.rewrite (`length (map ... (reverseList xs))`).
	client.sendRequest("textDocument/codeAction", CodeActionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Range:        Range{Start: Position{Line: 4, Character: 15}, End: Position{Line: 4, Character: 15}},
		Context:      CodeActionContext{Only: []string{CodeActionKindRefactorRewrite}},
	})
	caResp2 := client.readMsg()
	if caResp2.Error != nil {
		t.Fatalf("codeAction line 4 error: %+v", caResp2.Error)
	}
	var actions2 []CodeAction
	if err := json.Unmarshal(caResp2.Result, &actions2); err != nil {
		t.Fatalf("unmarshal codeAction line 4: %v", err)
	}
	var rewriteAction2 *CodeAction
	for i := range actions2 {
		if actions2[i].Kind == CodeActionKindRefactorRewrite {
			rewriteAction2 = &actions2[i]
			break
		}
	}
	if rewriteAction2 == nil {
		t.Fatalf("expected refactor.rewrite CodeAction on line 4, got %+v", actions2)
	}
	if !strings.Contains(rewriteAction2.Title, "cost ") || !strings.Contains(rewriteAction2.Title, "->") || !strings.Contains(rewriteAction2.Title, "[") {
		t.Fatalf("expected E-Graph rewrite title to contain cost drop and rule derivation, got %q", rewriteAction2.Title)
	}
	if rewriteAction2.Edit == nil || len(rewriteAction2.Edit.Changes[uri]) == 0 {
		t.Fatalf("expected E-Graph rewrite WorkspaceEdit, got %+v", rewriteAction2.Edit)
	}
	t.Logf("E-Graph refactor.rewrite title: %s -> %q", rewriteAction2.Title, rewriteAction2.Edit.Changes[uri][0].NewText)

	// 7. Apply BOTH edits (line 3 quickfix + line 4 E-Graph rewrite) and send didChange!
	var combinedEdits []TextEdit
	combinedEdits = append(combinedEdits, quickfixAction.Edit.Changes[uri]...)
	combinedEdits = append(combinedEdits, rewriteAction2.Edit.Changes[uri]...)
	fixedText := applyLSPTextEdits(initialText, combinedEdits)
	if !strings.Contains(fixedText, "builtins.hasAttr k s") {
		t.Fatalf("expected quickfix to produce builtins.hasAttr k s, got:\n%s", fixedText)
	}
	if !strings.Contains(fixedText, "builtins.length xs") {
		t.Fatalf("expected E-Graph rewrite to produce builtins.length xs, got:\n%s", fixedText)
	}

	client.sendNotification("textDocument/didChange", DidChangeTextDocumentParams{
		TextDocument: VersionedTextDocumentIdentifier{URI: uri, Version: 2},
		ContentChanges: []TextDocumentContentChangeEvent{
			{Text: fixedText},
		},
	})
	diagAfterFixMsg := client.readMsg()
	if diagAfterFixMsg.Method != "textDocument/publishDiagnostics" {
		t.Fatalf("expected publishDiagnostics after didChange, got %q", diagAfterFixMsg.Method)
	}
	var pubAfter PublishDiagnosticsParams
	if err := json.Unmarshal(diagAfterFixMsg.Params, &pubAfter); err != nil {
		t.Fatalf("unmarshal publishDiagnostics after fix: %v", err)
	}
	if len(pubAfter.Diagnostics) != 0 {
		t.Fatalf("expected 0 diagnostics after applying quickfix + E-Graph rewrite, got %d: %+v\nFixed text:\n%s",
			len(pubAfter.Diagnostics), pubAfter.Diagnostics, fixedText)
	}

	// 8. didSave with text re-publishes diagnostics.
	client.sendNotification("textDocument/didSave", DidSaveTextDocumentParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Text:         &initialText,
	})
	saveDiagMsg := client.readMsg()
	var pubSave PublishDiagnosticsParams
	if err := json.Unmarshal(saveDiagMsg.Params, &pubSave); err != nil {
		t.Fatalf("unmarshal publishDiagnostics after didSave: %v", err)
	}
	if len(pubSave.Diagnostics) == 0 {
		t.Fatalf("expected diagnostics after didSave with initialText")
	}

	// 9. didClose clears diagnostics.
	client.sendNotification("textDocument/didClose", DidCloseTextDocumentParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
	})
	closeDiagMsg := client.readMsg()
	var pubClose PublishDiagnosticsParams
	if err := json.Unmarshal(closeDiagMsg.Params, &pubClose); err != nil {
		t.Fatalf("unmarshal publishDiagnostics after didClose: %v", err)
	}
	if len(pubClose.Diagnostics) != 0 {
		t.Fatalf("expected empty diagnostics after didClose, got %+v", pubClose.Diagnostics)
	}

	// 10. shutdown -> null result, then exit -> clean return.
	client.sendRequest("shutdown", nil)
	shutResp := client.readMsg()
	if shutResp.Error != nil {
		t.Fatalf("shutdown error: %+v", shutResp.Error)
	}
	if strings.TrimSpace(string(shutResp.Result)) != "null" {
		t.Fatalf("shutdown result = %s, want null", string(shutResp.Result))
	}

	// Requests after shutdown must return InvalidRequest (-32600).
	client.sendRequest("textDocument/hover", TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     Position{Line: 0, Character: 0},
	})
	postShutResp := client.readMsg()
	if postShutResp.Error == nil || postShutResp.Error.Code != errInvalidRequest {
		t.Fatalf("expected InvalidRequest after shutdown, got %+v", postShutResp)
	}

	client.sendNotification("exit", nil)
	_ = clientW.Close()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("RunStdio returned error on clean shutdown+exit: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for RunStdio to exit")
	}
}

func TestLSPUnknownMethodsAndIncrementalChange(t *testing.T) {
	clientR, serverW := io.Pipe()
	serverR, clientW := io.Pipe()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- RunStdio(ctx, serverR, serverW)
	}()

	client := &lspTestClient{
		t: t,
		w: clientW,
		r: bufio.NewReader(clientR),
	}

	// Unknown notification should be ignored without sending any response.
	client.sendNotification("$/cancelRequest", map[string]any{"id": 99})

	// Unknown request should return MethodNotFound (-32601).
	client.sendRequest("workspace/unknownMethod", map[string]any{})
	resp := client.readMsg()
	if resp.Error == nil || resp.Error.Code != errMethodNotFound {
		t.Fatalf("expected MethodNotFound (-32601), got %+v", resp)
	}

	// Open clean document, then apply incremental change introducing PERF011.
	uri := "file:///workspace/inc.nix"
	client.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{
			URI:        uri,
			LanguageID: "nix",
			Version:    1,
			Text:       "attrs: attrs == {}\n",
		},
	})
	m1 := client.readMsg()
	var p1 PublishDiagnosticsParams
	_ = json.Unmarshal(m1.Params, &p1)
	if len(p1.Diagnostics) != 0 {
		t.Fatalf("expected 0 diagnostics initially, got %+v", p1.Diagnostics)
	}

	// Replace "attrs == {}" with "builtins.length (builtins.attrNames attrs) == 0".
	client.sendNotification("textDocument/didChange", DidChangeTextDocumentParams{
		TextDocument: VersionedTextDocumentIdentifier{URI: uri, Version: 2},
		ContentChanges: []TextDocumentContentChangeEvent{
			{
				Range: &Range{
					Start: Position{Line: 0, Character: 7},
					End:   Position{Line: 0, Character: 18},
				},
				Text: "builtins.length (builtins.attrNames attrs) == 0",
			},
		},
	})
	m2 := client.readMsg()
	var p2 PublishDiagnosticsParams
	_ = json.Unmarshal(m2.Params, &p2)
	if len(p2.Diagnostics) == 0 || p2.Diagnostics[0].Code != "PERF011" {
		t.Fatalf("expected PERF011 after incremental change, got %+v", p2.Diagnostics)
	}

	// Context.Only = ["quickfix"] should return only quickfix actions (no refactor.rewrite).
	client.sendRequest("textDocument/codeAction", CodeActionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Range:        p2.Diagnostics[0].Range,
		Context:      CodeActionContext{Only: []string{CodeActionKindQuickFix}},
	})
	caResp := client.readMsg()
	var actions []CodeAction
	if err := json.Unmarshal(caResp.Result, &actions); err != nil {
		t.Fatalf("unmarshal codeAction: %v", err)
	}
	if len(actions) == 0 {
		t.Fatalf("expected at least 1 quickfix action")
	}
	for _, a := range actions {
		if a.Kind != CodeActionKindQuickFix {
			t.Fatalf("expected only quickfix actions when Only=[quickfix], got %+v", a)
		}
	}

	// Close client write pipe -> EOF exits cleanly.
	_ = clientW.Close()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("RunStdio returned error on EOF: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for RunStdio to exit on EOF")
	}
}

func TestLSPFramingStringIDsParseErrorAndContextCancel(t *testing.T) {
	clientR, serverW := io.Pipe()
	serverR, clientW := io.Pipe()

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- RunStdioWithOptions(ctx, serverR, serverW, Options{Target: "iets"})
	}()

	br := bufio.NewReader(clientR)

	// 1. Send malformed JSON with extra Content-Type header and lowercase content-length.
	badBody := []byte("{not valid json")
	rawFrame := "Content-Type: application/vscode-jsonrpc; charset=utf-8\r\n" +
		"content-length: 15\r\n\r\n" + string(badBody)
	if _, err := io.WriteString(clientW, rawFrame); err != nil {
		t.Fatalf("write bad frame: %v", err)
	}
	respBytes, err := ReadMessage(br)
	if err != nil {
		t.Fatalf("ReadMessage after parse error: %v", err)
	}
	var errResp rawLSPMessage
	if err := json.Unmarshal(respBytes, &errResp); err != nil {
		t.Fatalf("unmarshal parse error response: %v", err)
	}
	if errResp.Error == nil || errResp.Error.Code != errParseError {
		t.Fatalf("expected ParseError (-32700), got %+v", errResp)
	}

	// 2. Subsequent valid request with string ID should still succeed.
	reqBody := []byte(`{"jsonrpc":"2.0","id":"req-str-1","method":"initialize","params":{}}`)
	if err := WriteMessage(clientW, reqBody); err != nil {
		t.Fatalf("write string-id initialize: %v", err)
	}
	okBytes, err := ReadMessage(br)
	if err != nil {
		t.Fatalf("ReadMessage string-id initialize: %v", err)
	}
	var okResp rawLSPMessage
	if err := json.Unmarshal(okBytes, &okResp); err != nil {
		t.Fatalf("unmarshal string-id initialize: %v", err)
	}
	if okResp.ID == nil || string(*okResp.ID) != `"req-str-1"` {
		t.Fatalf("expected string ID \"req-str-1\", got %v", okResp.ID)
	}
	if okResp.Error != nil {
		t.Fatalf("unexpected error on string-id initialize: %+v", okResp.Error)
	}

	// 3. Cancel context while server is blocked reading -> exits promptly with context.Canceled.
	cancel()
	select {
	case err := <-errCh:
		if err != context.Canceled {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for RunStdio to exit on ctx.Cancel")
	}
	_ = clientW.Close()
}

