package mcp

import (
	"bytes"
	"encoding/json"
	"regexp"
)

const (
	// JSONRPCVersion is the JSON-RPC protocol version carried by every message.
	JSONRPCVersion = "2.0"

	// ServerName is the fixed MCP server identifier required by RFC section 5.2.
	ServerName = "caliper"

	// ServerVersion is reported in initialize serverInfo.
	ServerVersion = "0.1.0"

	// DefaultProtocolVersion is returned when the client requests an unsupported version.
	DefaultProtocolVersion = "2025-03-26"
)

// JSON-RPC 2.0 standard error codes.
const (
	ErrCodeParse          = -32700
	ErrCodeInvalidRequest = -32600
	ErrCodeMethodNotFound = -32601
	ErrCodeInvalidParams  = -32602
	ErrCodeInternal       = -32603
)

// ToolNameRegex enforces RFC section 5.2 tool naming compatible across all 6 CLIs.
var ToolNameRegex = regexp.MustCompile(`^[a-z0-9_]+$`)

// SupportedProtocolVersions lists MCP protocol versions supported by this server,
// ordered from newest to oldest.
var SupportedProtocolVersions = []string{
	"2025-06-18",
	"2025-03-26",
	"2024-11-05",
}

// NegotiateProtocolVersion echoes clientVersion if supported, otherwise returns
// DefaultProtocolVersion.
func NegotiateProtocolVersion(clientVersion string) string {
	for _, v := range SupportedProtocolVersions {
		if clientVersion == v {
			return v
		}
	}
	return DefaultProtocolVersion
}

// Request represents an incoming JSON-RPC 2.0 request or notification.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// IsNotification reports whether the message omits an id field.
func (r Request) IsNotification() bool {
	return len(bytes.TrimSpace(r.ID)) == 0
}

// Response represents an outgoing JSON-RPC 2.0 response.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError describes a JSON-RPC 2.0 protocol error.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// InitializeParams carries MCP initialize request fields.
type InitializeParams struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities,omitempty"`
	ClientInfo      ClientInfo     `json:"clientInfo,omitempty"`
}

// ClientInfo identifies the connecting MCP client.
type ClientInfo struct {
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
}

// InitializeResult is returned from the MCP initialize method.
type InitializeResult struct {
	ProtocolVersion string       `json:"protocolVersion"`
	Capabilities    Capabilities `json:"capabilities"`
	ServerInfo      ServerInfo   `json:"serverInfo"`
}

// ServerInfo identifies this MCP server.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Capabilities advertises supported MCP server features.
type Capabilities struct {
	Tools *ToolsCapability `json:"tools,omitempty"`
}

// ToolsCapability describes tools support.
type ToolsCapability struct {
	ListChanged bool `json:"listChanged,omitempty"`
}

// ToolAnnotations provides safety hints required by CLI plan/read-only modes.
type ToolAnnotations struct {
	ReadOnlyHint    *bool `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool `json:"destructiveHint,omitempty"`
	OpenWorldHint   *bool `json:"openWorldHint,omitempty"`
}

// Tool defines an MCP tool entry returned by tools/list.
type Tool struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	InputSchema map[string]any   `json:"inputSchema"`
	Annotations *ToolAnnotations `json:"annotations,omitempty"`
}

// ListToolsResult wraps the tools list response.
type ListToolsResult struct {
	Tools []Tool `json:"tools"`
}

// CallToolParams carries parameters for tools/call.
type CallToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// CallToolResult carries the result or tool-level error from tools/call.
type CallToolResult struct {
	Content []ContentBlock `json:"content"`
	IsError bool           `json:"isError,omitempty"`
}

// ContentBlock represents one content element inside CallToolResult.
type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func boolPtr(v bool) *bool {
	return &v
}

func cloneAnnotations(a *ToolAnnotations) *ToolAnnotations {
	if a == nil {
		return nil
	}
	cp := &ToolAnnotations{}
	if a.ReadOnlyHint != nil {
		cp.ReadOnlyHint = boolPtr(*a.ReadOnlyHint)
	}
	if a.DestructiveHint != nil {
		cp.DestructiveHint = boolPtr(*a.DestructiveHint)
	}
	if a.OpenWorldHint != nil {
		cp.OpenWorldHint = boolPtr(*a.OpenWorldHint)
	}
	return cp
}
