// Package hc implements a pure-stdlib JSON-RPC 2.0 client for the
// herdr-core (hc v0.1.23) OpenRPC 1.3.2 protocol.
package hc

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// MaxPutBytes is the maximum raw payload size accepted by terminal.put (8 MiB).
const MaxPutBytes = 8 * 1024 * 1024

// ErrCodeServer is the JSON-RPC 2.0 server error code used by herdr-core
// for structured domain errors carrying data.{kind,hint}.
const ErrCodeServer = -32000

// ErrPutTooLarge is returned when a TerminalPut payload exceeds MaxPutBytes.
var ErrPutTooLarge = errors.New("hc: put payload exceeds MaxPutBytes (8 MiB)")

// ErrClosed is returned when an operation is attempted on a closed client.
var ErrClosed = errors.New("hc: client closed")

// ErrSubscribeUnsupported is returned when SubscribeEvents is called on a client
// constructed without a dial function for dedicated subscription connections.
var ErrSubscribeUnsupported = errors.New("hc: dedicated dialer is required for SubscribeEvents")

// HelloParams contains parameters for the hello handshake method.
type HelloParams struct {
	Client  string `json:"client,omitempty"`
	Version string `json:"version,omitempty"`
	Framed  bool   `json:"framed,omitempty"`
}

// HelloResult contains the server metadata returned by hello.
type HelloResult struct {
	Version  string   `json:"version,omitempty"`
	Protocol string   `json:"protocol,omitempty"`
	Session  string   `json:"session,omitempty"`
	Machine  string   `json:"machine,omitempty"`
	Server   string   `json:"server,omitempty"`
	OS       string   `json:"os,omitempty"`
	Framed   bool     `json:"framed,omitempty"`
	Methods  []string `json:"methods,omitempty"`
}

// Status represents OSC 7501 structured agent/terminal status.
type Status struct {
	App      string `json:"app,omitempty"`
	State    string `json:"state,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Progress *int   `json:"progress,omitempty"`
	Title    string `json:"title,omitempty"`
	Msg      string `json:"msg,omitempty"`
}

// FirstMessage reports the delivery outcome of an initial prompt sent on run.
type FirstMessage struct {
	Sent    bool   `json:"sent"`
	Started bool   `json:"started"`
	Reason  string `json:"reason,omitempty"`
	Turn    *int   `json:"turn,omitempty"`
}

// Terminal represents a herdr-core terminal record returned by OpenRPC methods.
type Terminal struct {
	Address       string            `json:"address"`
	Argv          []string          `json:"argv,omitempty"`
	Cwd           string            `json:"cwd,omitempty"`
	DieWithParent bool              `json:"die_with_parent,omitempty"`
	ExitCode      *int              `json:"exit_code,omitempty"`
	FinishedMs    *int64            `json:"finished_ms,omitempty"`
	CreatedMs     int64             `json:"created_ms,omitempty"`
	Labels        map[string]string `json:"labels,omitempty"`
	Name          string            `json:"name,omitempty"`
	Parent        string            `json:"parent,omitempty"`
	State         string            `json:"state,omitempty"`
	Status        *Status           `json:"status,omitempty"`
	Turn          int               `json:"turn,omitempty"`
	FirstMessage  *FirstMessage     `json:"first_message,omitempty"`
}

// RunParams contains parameters for terminal.run.
type RunParams struct {
	Argv          []string          `json:"argv,omitempty"`
	Line          string            `json:"line,omitempty"`
	Cwd           string            `json:"cwd,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	Name          string            `json:"name,omitempty"`
	Labels        map[string]string `json:"labels,omitempty"`
	Parent        string            `json:"parent,omitempty"`
	OutliveParent bool              `json:"outlive_parent,omitempty"`
	NoParent      bool              `json:"no_parent,omitempty"`
	NoNotify      bool              `json:"no_notify,omitempty"`
	Keep          bool              `json:"keep,omitempty"`
	Rm            bool              `json:"rm,omitempty"`
	On            string            `json:"on,omitempty"`
	Wait          bool              `json:"wait,omitempty"`
	Timeout       *float64          `json:"timeout,omitempty"`
}

// RunResult contains the terminal record returned by terminal.run.
type RunResult struct {
	Address       string            `json:"address"`
	Argv          []string          `json:"argv,omitempty"`
	Cwd           string            `json:"cwd,omitempty"`
	DieWithParent bool              `json:"die_with_parent,omitempty"`
	ExitCode      *int              `json:"exit_code,omitempty"`
	FinishedMs    *int64            `json:"finished_ms,omitempty"`
	CreatedMs     int64             `json:"created_ms,omitempty"`
	Labels        map[string]string `json:"labels,omitempty"`
	Name          string            `json:"name,omitempty"`
	Parent        string            `json:"parent,omitempty"`
	State         string            `json:"state,omitempty"`
	Status        *Status           `json:"status,omitempty"`
	Turn          int               `json:"turn,omitempty"`
	FirstMessage  *FirstMessage     `json:"first_message,omitempty"`
}

// ListParams contains filter options for terminal.list.
type ListParams struct {
	All    bool              `json:"all,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
	Parent string            `json:"parent,omitempty"`
	State  string            `json:"state,omitempty"`
	On     string            `json:"on,omitempty"`
}

// ListResult contains terminals returned by terminal.list.
type ListResult struct {
	Terminals []Terminal `json:"terminals"`
}

// GetParams identifies a terminal for terminal.get.
type GetParams struct {
	Terminal string `json:"terminal"`
}

// KillParams contains parameters for terminal.kill.
type KillParams struct {
	Terminal string `json:"terminal"`
	Signal   string `json:"signal,omitempty"`
}

// RmParams contains parameters for terminal.rm.
type RmParams struct {
	Terminal string `json:"terminal"`
	Force    bool   `json:"force,omitempty"`
}

// LabelParams contains parameters for terminal.label.
type LabelParams struct {
	Terminal string            `json:"terminal"`
	Labels   map[string]string `json:"labels"`
}

// SendParams contains parameters for terminal.send.
type SendParams struct {
	Terminal string   `json:"terminal"`
	Text     string   `json:"text"`
	If       string   `json:"if,omitempty"`
	Force    bool     `json:"force,omitempty"`
	Wait     bool     `json:"wait,omitempty"`
	Timeout  *float64 `json:"timeout,omitempty"`
	Caller   string   `json:"caller,omitempty"`
}

// SendResult contains the delivery receipt returned by terminal.send.
type SendResult struct {
	Sent     bool      `json:"sent"`
	Started  bool      `json:"started"`
	Reason   string    `json:"reason,omitempty"`
	Turn     *int      `json:"turn,omitempty"`
	Status   *Status   `json:"status,omitempty"`
	State    string    `json:"state,omitempty"`
	Terminal *Terminal `json:"terminal,omitempty"`
	ExitCode *int      `json:"exit_code,omitempty"`
}

// WaitParams contains parameters for terminal.wait.
type WaitParams struct {
	Terminal string   `json:"terminal,omitempty"`
	Children string   `json:"children,omitempty"`
	Output   bool     `json:"output,omitempty"`
	Timeout  *float64 `json:"timeout,omitempty"`
	Caller   string   `json:"caller,omitempty"`
}

// WaitResult contains the outcome returned by terminal.wait.
type WaitResult struct {
	Terminal  string     `json:"terminal,omitempty"`
	State     string     `json:"state,omitempty"`
	Status    *Status    `json:"status,omitempty"`
	ExitCode  *int       `json:"exit_code,omitempty"`
	Turn      *int       `json:"turn,omitempty"`
	TimedOut  bool       `json:"timed_out,omitempty"`
	Output    string     `json:"output,omitempty"`
	Reason    string     `json:"reason,omitempty"`
	Terminals []Terminal `json:"terminals,omitempty"`
}

// ReadParams contains parameters for terminal.read.
type ReadParams struct {
	Terminal string `json:"terminal"`
	Lines    int    `json:"lines,omitempty"`
	Tail     bool   `json:"tail,omitempty"`
	Raw      bool   `json:"raw,omitempty"`
}

// ReadResult contains output returned by terminal.read.
type ReadResult struct {
	Terminal  string   `json:"terminal,omitempty"`
	Text      string   `json:"text,omitempty"`
	Output    string   `json:"output,omitempty"`
	Lines     []string `json:"lines,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	State     string   `json:"state,omitempty"`
	ExitCode  *int     `json:"exit_code,omitempty"`
}

// PutParams is the wire payload for terminal.put with base64-encoded Data.
type PutParams struct {
	Terminal string `json:"terminal"`
	Name     string `json:"name"`
	Data     string `json:"data"`
}

// PutResult contains the destination path returned by terminal.put.
type PutResult struct {
	Path string `json:"path"`
	Size int64  `json:"size,omitempty"`
}

// TemplateInfo describes a template returned by templates.list.
type TemplateInfo struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Command     string            `json:"command,omitempty"`
	Argv        []string          `json:"argv,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
}

// TemplatesResult contains templates returned by templates.list.
type TemplatesResult struct {
	Templates []TemplateInfo `json:"templates"`
}

// SubscribeParams contains filters for events.subscribe.
type SubscribeParams struct {
	Terminal   string            `json:"terminal,omitempty"`
	ChildrenOf string            `json:"children_of,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	Docs       []string          `json:"docs,omitempty"`
}

// SubscribeResult contains the acknowledgement returned by events.subscribe.
type SubscribeResult struct {
	SubscriptionID string `json:"subscription_id,omitempty"`
	Seq            uint64 `json:"seq,omitempty"`
	Subscribed     bool   `json:"subscribed,omitempty"`
}

// EventFrame represents a server-pushed frame from events.subscribe.
// Kind is one of "event", "heartbeat", or "missed".
type EventFrame struct {
	Kind     string          `json:"kind,omitempty"`
	Seq      uint64          `json:"seq,omitempty"`
	Type     string          `json:"type,omitempty"`
	Terminal string          `json:"terminal,omitempty"`
	Machine  string          `json:"machine,omitempty"`
	Data     json.RawMessage `json:"data,omitempty"`
}

// RPCErrorData holds structured details carried in JSON-RPC -32000 errors.
type RPCErrorData struct {
	Kind string `json:"kind,omitempty"`
	Hint string `json:"hint,omitempty"`
}

// RPCError represents a JSON-RPC 2.0 error object returned by herdr-core.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    *RPCErrorData   `json:"data,omitempty"`
	RawData json.RawMessage `json:"-"`
}

// UnmarshalJSON decodes an RPCError while preserving raw data even when it does
// not conform to the {kind,hint} object shape.
func (e *RPCError) UnmarshalJSON(b []byte) error {
	var raw struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data,omitempty"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	e.Code = raw.Code
	e.Message = raw.Message
	e.Data = nil
	if len(raw.Data) > 0 && string(raw.Data) != "null" {
		e.RawData = append(json.RawMessage(nil), raw.Data...)
		var data RPCErrorData
		if err := json.Unmarshal(raw.Data, &data); err == nil {
			e.Data = &data
		}
	} else {
		e.RawData = nil
	}
	return nil
}

// Error implements the error interface.
func (e *RPCError) Error() string {
	if e == nil {
		return "<nil>"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "hc rpc error %d", e.Code)
	if e.Data != nil && e.Data.Kind != "" {
		fmt.Fprintf(&b, " (%s)", e.Data.Kind)
	}
	if e.Message != "" {
		fmt.Fprintf(&b, ": %s", e.Message)
	}
	if e.Data != nil && e.Data.Hint != "" {
		fmt.Fprintf(&b, " (hint: %s)", e.Data.Hint)
	}
	return b.String()
}

// IsErrorKind reports whether err is (or wraps) an RPCError with data.kind == kind.
func IsErrorKind(err error, kind string) bool {
	if err == nil || kind == "" {
		return false
	}
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) {
		return false
	}
	return rpcErr != nil && rpcErr.Data != nil && rpcErr.Data.Kind == kind
}
