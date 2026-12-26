package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

const (
	// ProtocolVersion is the MCP protocol version implemented by this server.
	ProtocolVersion = "2024-11-05"
	// ServerName is reported in MCP initialize serverInfo.
	ServerName = "nixperf"
	// DefaultServerVersion is reported when no explicit version is configured.
	DefaultServerVersion = "0.1.0"
)

// Standard JSON-RPC 2.0 error codes.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// Request represents an incoming JSON-RPC 2.0 request or notification.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Response represents an outgoing JSON-RPC 2.0 response.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError is a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// ContentBlock is an MCP tool output content item.
type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// CallToolResult is the MCP tools/call response payload.
type CallToolResult struct {
	Content []ContentBlock `json:"content"`
	IsError bool           `json:"isError"`
}

// ToolDefinition describes a single MCP tool for tools/list.
type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// ToolHandler executes an MCP tool call given raw JSON arguments.
type ToolHandler func(ctx context.Context, args json.RawMessage) (string, error)

type registeredTool struct {
	def     ToolDefinition
	handler ToolHandler
}

// Server is a zero-dependency MCP stdio JSON-RPC 2.0 server for nixperf.
type Server struct {
	version   string
	toolOrder []string
	tools     map[string]registeredTool
	writeMu   sync.Mutex
}

// NewServer constructs an MCP Server pre-loaded with all nixperf tools.
func NewServer(version string) *Server {
	if version == "" {
		version = DefaultServerVersion
	}
	s := &Server{
		version: version,
		tools:   make(map[string]registeredTool),
	}
	s.registerDefaultTools()
	return s
}

func (s *Server) registerTool(def ToolDefinition, handler ToolHandler) {
	if _, exists := s.tools[def.Name]; !exists {
		s.toolOrder = append(s.toolOrder, def.Name)
	}
	s.tools[def.Name] = registeredTool{def: def, handler: handler}
}

// Tools returns the ordered list of registered MCP tool definitions.
func (s *Server) Tools() []ToolDefinition {
	out := make([]ToolDefinition, 0, len(s.toolOrder))
	for _, name := range s.toolOrder {
		out = append(out, s.tools[name].def)
	}
	return out
}

// RunStdio runs the newline-delimited JSON-RPC 2.0 MCP server over r and w
// until EOF on r or ctx cancellation.
func RunStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	return NewServer(DefaultServerVersion).Serve(ctx, r, w)
}

// Serve reads newline-delimited JSON-RPC 2.0 messages from r and writes responses to w.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	type readResult struct {
		line []byte
		err  error
	}

	br := bufio.NewReader(r)
	lineCh := make(chan readResult, 1)
	stopRead := make(chan struct{})
	defer close(stopRead)

	go func() {
		for {
			line, err := br.ReadBytes('\n')
			select {
			case lineCh <- readResult{line: line, err: err}:
			case <-stopRead:
				return
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case res := <-lineCh:
			trimmed := bytes.TrimSpace(res.line)
			if len(trimmed) > 0 {
				if resp := s.HandleMessage(ctx, trimmed); resp != nil {
					if err := s.writeResponse(w, resp); err != nil {
						return fmt.Errorf("mcp write response: %w", err)
					}
				}
			}

			if res.err != nil {
				if errors.Is(res.err, io.EOF) {
					return nil
				}
				return fmt.Errorf("mcp read input: %w", res.err)
			}
		}
	}
}

func (s *Server) writeResponse(w io.Writer, resp *Response) error {
	raw, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := w.Write(raw); err != nil {
		return err
	}
	if flusher, ok := w.(interface{ Flush() error }); ok {
		return flusher.Flush()
	}
	return nil
}

// HandleMessage processes a single JSON-RPC 2.0 payload and returns the response,
// or nil for notifications that require no reply.
func (s *Server) HandleMessage(ctx context.Context, payload []byte) *Response {
	var req Request
	if err := json.Unmarshal(payload, &req); err != nil {
		return errorResponse(nil, CodeParseError, fmt.Sprintf("parse error: %v", err))
	}

	isNotification := len(bytes.TrimSpace(req.ID)) == 0

	if req.JSONRPC != "2.0" || req.Method == "" {
		if isNotification {
			return nil
		}
		return errorResponse(req.ID, CodeInvalidRequest, "invalid JSON-RPC 2.0 request")
	}

	switch req.Method {
	case "initialize":
		return s.handleInitialize(req)
	case "notifications/initialized", "initialized":
		// Notification: no response.
		return nil
	case "notifications/cancelled":
		// Notification: no response.
		return nil
	case "ping":
		if isNotification {
			return nil
		}
		return resultResponse(req.ID, map[string]any{})
	case "tools/list":
		if isNotification {
			return nil
		}
		return resultResponse(req.ID, map[string]any{
			"tools": s.Tools(),
		})
	case "tools/call":
		if isNotification {
			return nil
		}
		return s.handleToolsCall(ctx, req)
	default:
		if isNotification {
			return nil
		}
		return errorResponse(req.ID, CodeMethodNotFound, fmt.Sprintf("method not found: %s", req.Method))
	}
}

func (s *Server) handleInitialize(req Request) *Response {
	return resultResponse(req.ID, map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities": map[string]any{
			"tools": map[string]any{},
		},
		"serverInfo": map[string]any{
			"name":    ServerName,
			"version": s.version,
		},
	})
}

type callToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func (s *Server) handleToolsCall(ctx context.Context, req Request) *Response {
	var params callToolParams
	if len(bytes.TrimSpace(req.Params)) == 0 {
		return errorResponse(req.ID, CodeInvalidParams, "missing params for tools/call")
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return errorResponse(req.ID, CodeInvalidParams, fmt.Sprintf("invalid tools/call params: %v", err))
	}
	if params.Name == "" {
		return errorResponse(req.ID, CodeInvalidParams, "missing tool name")
	}

	tool, ok := s.tools[params.Name]
	if !ok {
		return errorResponse(req.ID, CodeInvalidParams, fmt.Sprintf("unknown tool: %s", params.Name))
	}

	text, err := invokeToolSafely(ctx, tool.handler, params.Arguments)
	if err != nil {
		return resultResponse(req.ID, CallToolResult{
			Content: []ContentBlock{{Type: "text", Text: err.Error()}},
			IsError: true,
		})
	}
	return resultResponse(req.ID, CallToolResult{
		Content: []ContentBlock{{Type: "text", Text: text}},
		IsError: false,
	})
}

func invokeToolSafely(ctx context.Context, handler ToolHandler, args json.RawMessage) (out string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("internal tool panic: %v", r)
		}
	}()
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage(`{}`)
	}
	return handler(ctx, args)
}

func resultResponse(id json.RawMessage, result any) *Response {
	return &Response{
		JSONRPC: "2.0",
		ID:      normalizeID(id),
		Result:  result,
	}
}

func errorResponse(id json.RawMessage, code int, msg string) *Response {
	return &Response{
		JSONRPC: "2.0",
		ID:      normalizeID(id),
		Error: &RPCError{
			Code:    code,
			Message: msg,
		},
	}
}

func normalizeID(id json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(id)
	if len(trimmed) == 0 {
		return json.RawMessage("null")
	}
	cp := make(json.RawMessage, len(trimmed))
	copy(cp, trimmed)
	return cp
}
