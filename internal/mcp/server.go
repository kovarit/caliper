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

// Server implements a newline-delimited JSON-RPC 2.0 MCP server over stdio.
// It never writes diagnostic logs to the response writer.
type Server struct {
	svc     Service
	caller  CallerContext
	tools   map[string]toolSpec
	writeMu sync.Mutex
}

// NewServer constructs a Server bound to svc and the fixed caller identity.
func NewServer(svc Service, caller CallerContext) *Server {
	specs := buildToolSpecs()
	toolMap := make(map[string]toolSpec, len(specs))
	for _, spec := range specs {
		toolMap[spec.tool.Name] = spec
	}
	return &Server{
		svc:    svc,
		caller: caller,
		tools:  toolMap,
	}
}

// Serve reads newline-delimited JSON-RPC messages from r and writes responses to w
// until EOF, context cancellation, or an I/O error occurs.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	reader := bufio.NewReader(r)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, readErr := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			resp := s.handleLine(ctx, line)
			if resp != nil {
				if err := s.writeResponse(w, resp); err != nil {
					return err
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

func (s *Server) handleLine(ctx context.Context, line []byte) *Response {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return nil
	}
	var req Request
	if err := json.Unmarshal(trimmed, &req); err != nil {
		return errorResponse(json.RawMessage("null"), ErrCodeParse, fmt.Sprintf("parse error: %v", err))
	}
	if req.JSONRPC != JSONRPCVersion || req.Method == "" {
		if req.IsNotification() {
			return errorResponse(json.RawMessage("null"), ErrCodeInvalidRequest, "invalid request: missing jsonrpc 2.0 or method")
		}
		return errorResponse(req.ID, ErrCodeInvalidRequest, "invalid request: missing jsonrpc 2.0 or method")
	}
	if req.IsNotification() {
		return nil
	}
	return s.dispatch(ctx, req)
}

func (s *Server) dispatch(ctx context.Context, req Request) *Response {
	switch req.Method {
	case "initialize":
		var params InitializeParams
		if err := unmarshalObject(req.Params, &params, true); err != nil {
			return errorResponse(req.ID, ErrCodeInvalidParams, fmt.Sprintf("invalid initialize params: %v", err))
		}
		result := InitializeResult{
			ProtocolVersion: NegotiateProtocolVersion(params.ProtocolVersion),
			Capabilities: Capabilities{
				Tools: &ToolsCapability{ListChanged: false},
			},
			ServerInfo: ServerInfo{
				Name:    ServerName,
				Version: ServerVersion,
			},
		}
		return resultResponse(req.ID, result)

	case "ping":
		return resultResponse(req.ID, map[string]any{})

	case "tools/list":
		return resultResponse(req.ID, ListToolsResult{Tools: Tools()})

	case "tools/call":
		return s.handleToolCall(ctx, req)

	default:
		return errorResponse(req.ID, ErrCodeMethodNotFound, fmt.Sprintf("method not found: %s", req.Method))
	}
}

func (s *Server) handleToolCall(ctx context.Context, req Request) *Response {
	var params CallToolParams
	if err := unmarshalObject(req.Params, &params, false); err != nil {
		return errorResponse(req.ID, ErrCodeInvalidParams, fmt.Sprintf("invalid tools/call params: %v", err))
	}
	if params.Name == "" {
		return errorResponse(req.ID, ErrCodeInvalidParams, "invalid tools/call params: missing tool name")
	}
	spec, ok := s.tools[params.Name]
	if !ok {
		return errorResponse(req.ID, ErrCodeInvalidParams, fmt.Sprintf("unknown tool: %s", params.Name))
	}
	// Enforce RBAC strictly from server-bound caller identity before parsing args or invoking Service.
	if spec.leadOnly && s.caller.Role != RoleLead {
		return resultResponse(req.ID, toolErrorResult(fmt.Sprintf("permission denied: %s requires coordinator role 'lead'", spec.tool.Name)))
	}
	if s.svc == nil {
		return resultResponse(req.ID, toolErrorResult("service not configured"))
	}
	out, err := spec.invoke(ctx, s.svc, s.caller, params.Arguments)
	if err != nil {
		var ipErr *invalidParamsError
		if errors.As(err, &ipErr) {
			return errorResponse(req.ID, ErrCodeInvalidParams, ipErr.Error())
		}
		return resultResponse(req.ID, toolErrorResult(err.Error()))
	}
	return resultResponse(req.ID, toolSuccessResult(out))
}

func (s *Server) writeResponse(w io.Writer, resp *Response) error {
	payload, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = w.Write(payload)
	return err
}

func resultResponse(id json.RawMessage, result any) *Response {
	return &Response{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Result:  result,
	}
}

func errorResponse(id json.RawMessage, code int, msg string) *Response {
	if len(bytes.TrimSpace(id)) == 0 {
		id = json.RawMessage("null")
	}
	return &Response{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Error: &RPCError{
			Code:    code,
			Message: msg,
		},
	}
}
