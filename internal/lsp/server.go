package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"

	"github.com/ryantm/nixperf/internal/egraph"
	"github.com/ryantm/nixperf/internal/lint"
	"github.com/ryantm/nixperf/internal/nixparse"
)

const (
	defaultVersion    = "0.1.0"
	maxMessageBytes   = 64 * 1024 * 1024 // 64 MiB safety cap
	jsonRPCVersion    = "2.0"
	errParseError     = -32700
	errInvalidRequest = -32600
	errMethodNotFound = -32601
	errInvalidParams  = -32602
	errInternalError  = -32603
)

// Options configures the nixperf Language Server.
type Options struct {
	Lint    lint.Options
	Target  string // E-Graph cost model target: "nix" (default), "iets", or "both"
	Version string // serverInfo.version reported in initialize (default "0.1.0")
}

// Document holds the parsed AST, source bytes, and diagnostics for an open editor buffer.
type Document struct {
	URI         string
	Path        string
	LanguageID  string
	Version     int
	Text        string
	Src         []byte
	File        *nixparse.File
	Diagnostics []lint.Diagnostic
}

// Server is a zero-dependency LSP 3.17 language server for Nix performance diagnostics,
// rich hover documentation, deterministic quick fixes, and E-Graph superoptimization rewrites.
type Server struct {
	opts Options

	docMu sync.RWMutex
	docs  map[string]*Document

	writeMu sync.Mutex
	writer  io.Writer

	stateMu     sync.Mutex
	initialized bool
	shutdown    bool
	exited      bool
}

// NewServer creates a new LSP Server instance with the given options.
func NewServer(opts Options) *Server {
	if opts.Version == "" {
		opts.Version = defaultVersion
	}
	if opts.Target == "" {
		opts.Target = egraph.TargetNix
	}
	return &Server{
		opts: opts,
		docs: make(map[string]*Document),
	}
}

// RunStdio runs the nixperf LSP 3.17 server over an io.Reader/io.Writer pair (e.g. os.Stdin/os.Stdout)
// using default options until EOF, exit notification, or context cancellation.
func RunStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	return NewServer(Options{}).Serve(ctx, r, w)
}

// RunStdioWithOptions runs the nixperf LSP 3.17 server over r/w with custom Options.
func RunStdioWithOptions(ctx context.Context, r io.Reader, w io.Writer, opts Options) error {
	return NewServer(opts).Serve(ctx, r, w)
}

type rpcRequest struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method,omitempty"`
	Params  json.RawMessage  `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id"`
	Result  any              `json:"result"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcErrorResponse struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id"`
	Error   *rpcError        `json:"error"`
}

type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

func (r *rpcRequest) hasID() bool {
	if r.ID == nil {
		return false
	}
	trimmed := bytes.TrimSpace(*r.ID)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

// ReadMessage reads a single LSP JSON-RPC 2.0 frame delimited by Content-Length headers.
func ReadMessage(r *bufio.Reader) ([]byte, error) {
	contentLen := -1
	sawHeader := false

	for {
		line, err := r.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && len(line) == 0 && !sawHeader {
				return nil, io.EOF
			}
			if !errors.Is(err, io.EOF) {
				return nil, err
			}
			// Partial final line without newline before EOF.
			trimmed := strings.TrimRight(line, "\r\n")
			if trimmed == "" && sawHeader {
				break
			}
			return nil, io.ErrUnexpectedEOF
		}

		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			if !sawHeader {
				// Ignore stray blank lines before headers.
				continue
			}
			break
		}
		sawHeader = true

		key, val, ok := strings.Cut(trimmed, ":")
		if !ok {
			return nil, fmt.Errorf("malformed LSP header line: %q", trimmed)
		}
		if strings.EqualFold(strings.TrimSpace(key), "Content-Length") {
			n, convErr := strconv.Atoi(strings.TrimSpace(val))
			if convErr != nil || n < 0 || n > maxMessageBytes {
				return nil, fmt.Errorf("invalid Content-Length header: %q", strings.TrimSpace(val))
			}
			contentLen = n
		}
	}

	if contentLen < 0 {
		return nil, errors.New("missing Content-Length header")
	}

	body := make([]byte, contentLen)
	if _, err := io.ReadFull(r, body); err != nil {
		if contentLen > 0 && errors.Is(err, io.EOF) {
			return nil, io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return body, nil
}

// WriteMessage writes a single JSON-RPC 2.0 payload with standard LSP Content-Length framing.
func WriteMessage(w io.Writer, payload []byte) error {
	var buf bytes.Buffer
	buf.Grow(32 + len(payload))
	fmt.Fprintf(&buf, "Content-Length: %d\r\n\r\n", len(payload))
	buf.Write(payload)
	_, err := w.Write(buf.Bytes())
	return err
}

// Serve processes LSP JSON-RPC 2.0 messages from r and writes responses/notifications to w.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	s.writeMu.Lock()
	s.writer = w
	s.writeMu.Unlock()

	type readResult struct {
		body []byte
		err  error
	}

	br := bufio.NewReader(r)
	msgCh := make(chan readResult, 1)
	stopRead := make(chan struct{})
	defer close(stopRead)

	go func() {
		for {
			body, err := ReadMessage(br)
			select {
			case msgCh <- readResult{body: body, err: err}:
			case <-stopRead:
				return
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case res := <-msgCh:
			if res.err != nil {
				if errors.Is(res.err, io.EOF) {
					return nil
				}
				return res.err
			}
			done, err := s.handleRawMessage(ctx, res.body)
			if err != nil {
				return err
			}
			if done {
				return nil
			}
		}
	}
}

func (s *Server) sendResult(id *json.RawMessage, result any) error {
	payload, err := json.Marshal(rpcResponse{
		JSONRPC: jsonRPCVersion,
		ID:      id,
		Result:  result,
	})
	if err != nil {
		return err
	}
	return s.writePayload(payload)
}

func (s *Server) sendError(id *json.RawMessage, code int, msg string) error {
	payload, err := json.Marshal(rpcErrorResponse{
		JSONRPC: jsonRPCVersion,
		ID:      id,
		Error:   &rpcError{Code: code, Message: msg},
	})
	if err != nil {
		return err
	}
	return s.writePayload(payload)
}

func (s *Server) sendNotification(method string, params any) error {
	payload, err := json.Marshal(rpcNotification{
		JSONRPC: jsonRPCVersion,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return err
	}
	return s.writePayload(payload)
}

func (s *Server) writePayload(payload []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.writer == nil {
		return errors.New("lsp writer not initialized")
	}
	return WriteMessage(s.writer, payload)
}

func (s *Server) getDocument(uri string) (*Document, bool) {
	s.docMu.RLock()
	defer s.docMu.RUnlock()
	doc, ok := s.docs[uri]
	return doc, ok
}

func (s *Server) setDocument(doc *Document) {
	s.docMu.Lock()
	defer s.docMu.Unlock()
	s.docs[doc.URI] = doc
}

func (s *Server) deleteDocument(uri string) {
	s.docMu.Lock()
	defer s.docMu.Unlock()
	delete(s.docs, uri)
}

func (s *Server) isShutdown() bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.shutdown
}

func (s *Server) handleRawMessage(ctx context.Context, body []byte) (bool, error) {
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		// Parse error: respond only if we can't parse at all (id is null per JSON-RPC 2.0).
		nullID := json.RawMessage("null")
		if sendErr := s.sendError(&nullID, errParseError, "parse error: "+err.Error()); sendErr != nil {
			return false, sendErr
		}
		return false, nil
	}

	if req.Method == "" {
		// Response to a server-initiated request or invalid message; ignore notifications without method.
		if req.hasID() {
			if err := s.sendError(req.ID, errInvalidRequest, "missing method"); err != nil {
				return false, err
			}
		}
		return false, nil
	}

	if req.Method == "exit" {
		s.stateMu.Lock()
		s.exited = true
		s.stateMu.Unlock()
		return true, nil
	}

	if s.isShutdown() {
		if req.hasID() {
			if err := s.sendError(req.ID, errInvalidRequest, "server is shutting down"); err != nil {
				return false, err
			}
		}
		return false, nil
	}

	return false, s.dispatch(ctx, &req)
}

func (s *Server) dispatch(ctx context.Context, req *rpcRequest) error {
	switch req.Method {
	case "initialize":
		res, rpcErr := s.handleInitialize(req.Params)
		if !req.hasID() {
			return nil
		}
		if rpcErr != nil {
			return s.sendError(req.ID, rpcErr.Code, rpcErr.Message)
		}
		return s.sendResult(req.ID, res)

	case "initialized":
		s.stateMu.Lock()
		s.initialized = true
		s.stateMu.Unlock()
		return nil

	case "shutdown":
		s.stateMu.Lock()
		s.shutdown = true
		s.stateMu.Unlock()
		if req.hasID() {
			return s.sendResult(req.ID, nil)
		}
		return nil

	case "textDocument/didOpen":
		return s.handleDidOpen(req.Params)

	case "textDocument/didChange":
		return s.handleDidChange(req.Params)

	case "textDocument/didSave":
		return s.handleDidSave(req.Params)

	case "textDocument/didClose":
		return s.handleDidClose(req.Params)

	case "textDocument/hover":
		res, rpcErr := s.handleHover(req.Params)
		if !req.hasID() {
			return nil
		}
		if rpcErr != nil {
			return s.sendError(req.ID, rpcErr.Code, rpcErr.Message)
		}
		return s.sendResult(req.ID, res)

	case "textDocument/codeAction":
		res, rpcErr := s.handleCodeAction(ctx, req.Params)
		if !req.hasID() {
			return nil
		}
		if rpcErr != nil {
			return s.sendError(req.ID, rpcErr.Code, rpcErr.Message)
		}
		return s.sendResult(req.ID, res)

	default:
		// Ignore unknown notifications (such as $/cancelRequest, $/setTrace, workspace/*).
		if !req.hasID() {
			return nil
		}
		return s.sendError(req.ID, errMethodNotFound, fmt.Sprintf("method not found: %s", req.Method))
	}
}
