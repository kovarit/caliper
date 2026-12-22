package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// RoleLead is the only caller role authorized to execute management tools.
const RoleLead = "lead"

// Canonical MCP tool names matching RFC section 5.2 and ToolNameRegex.
const (
	ToolSwarmStatus = "swarm_status"
	ToolSwarmRead   = "swarm_read"
	ToolSwarmWait   = "swarm_wait"
	ToolSwarmPost   = "swarm_post"
	ToolSwarmAdd    = "swarm_add"
	ToolSwarmSwitch = "swarm_switch"
	ToolSwarmLand   = "swarm_land"
	ToolSwarmKill   = "swarm_kill"
)

// Environment variables binding caller identity for the stdio MCP process.
const (
	EnvSwarmID = "CALIPER_SWARM_ID"
	EnvMember  = "CALIPER_MEMBER"
	EnvRole    = "CALIPER_ROLE"
)

// CallerContext carries the server-bound identity of the invoking swarm member.
// Tool arguments must never override these fields.
type CallerContext struct {
	SwarmID string
	Member  string
	Role    string
}

// CallerFromEnv reads the bound caller identity from Caliper environment variables.
func CallerFromEnv() CallerContext {
	return CallerContext{
		SwarmID: strings.TrimSpace(os.Getenv(EnvSwarmID)),
		Member:  strings.TrimSpace(os.Getenv(EnvMember)),
		Role:    strings.TrimSpace(os.Getenv(EnvRole)),
	}
}

// StatusArgs holds arguments for swarm_status.
type StatusArgs struct {
	SwarmID string `json:"swarm_id,omitempty"`
}

// ReadArgs holds arguments for swarm_read.
type ReadArgs struct {
	Since int   `json:"since,omitempty"`
	Seqs  []int `json:"seqs,omitempty"`
	Limit int   `json:"limit,omitempty"`
}

// WaitArgs holds arguments for swarm_wait.
type WaitArgs struct {
	Since        int   `json:"since"`
	MentionsOnly *bool `json:"mentions_only,omitempty"`
	TimeoutSec   int   `json:"timeout_sec,omitempty"`
}

// Evidence mirrors board evidence fields using plain JSON-friendly types to
// avoid import cycles with internal/board or internal/orchestrator.
type Evidence struct {
	Cmd      string `json:"cmd"`
	Target   string `json:"target,omitempty"`
	ExitCode *int   `json:"exit_code"`
	Summary  string `json:"summary,omitempty"`
	TS       string `json:"ts,omitempty"`
}

// PostArgs holds arguments for swarm_post.
type PostArgs struct {
	Kind     string     `json:"kind"`
	Body     string     `json:"body"`
	Mentions []string   `json:"mentions,omitempty"`
	Refs     []int      `json:"refs,omitempty"`
	Evidence []Evidence `json:"evidence,omitempty"`
}

// AddArgs holds arguments for swarm_add.
type AddArgs struct {
	Name      string `json:"name"`
	Role      string `json:"role"`
	Engine    string `json:"engine"`
	Model     string `json:"model,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Brief     string `json:"brief"`
}

// SwitchArgs holds arguments for swarm_switch.
type SwitchArgs struct {
	Name   string `json:"name"`
	Engine string `json:"engine"`
	Model  string `json:"model,omitempty"`
	Reason string `json:"reason"`
}

// LandArgs holds arguments for swarm_land.
type LandArgs struct {
	Name   string `json:"name"`
	DryRun bool   `json:"dry_run,omitempty"`
}

// KillArgs holds arguments for swarm_kill.
type KillArgs struct {
	Name  string `json:"name"`
	Force bool   `json:"force,omitempty"`
}

// Service abstracts swarm control-plane operations invoked by MCP tool handlers.
type Service interface {
	Status(ctx context.Context, caller CallerContext, args StatusArgs) (any, error)
	Read(ctx context.Context, caller CallerContext, args ReadArgs) (any, error)
	Wait(ctx context.Context, caller CallerContext, args WaitArgs) (any, error)
	Post(ctx context.Context, caller CallerContext, args PostArgs) (any, error)
	Add(ctx context.Context, caller CallerContext, args AddArgs) (any, error)
	Switch(ctx context.Context, caller CallerContext, args SwitchArgs) (any, error)
	Land(ctx context.Context, caller CallerContext, args LandArgs) (any, error)
	Kill(ctx context.Context, caller CallerContext, args KillArgs) (any, error)
}

type toolSpec struct {
	tool     Tool
	leadOnly bool
	invoke   func(ctx context.Context, svc Service, caller CallerContext, raw json.RawMessage) (any, error)
}

func makeToolSpec[T any](
	tool Tool,
	leadOnly bool,
	fn func(ctx context.Context, svc Service, caller CallerContext, args T) (any, error),
) toolSpec {
	return toolSpec{
		tool:     tool,
		leadOnly: leadOnly,
		invoke: func(ctx context.Context, svc Service, caller CallerContext, raw json.RawMessage) (any, error) {
			var args T
			if err := unmarshalObject(raw, &args, true); err != nil {
				return nil, &invalidParamsError{msg: fmt.Sprintf("invalid arguments for %s: %v", tool.Name, err)}
			}
			return fn(ctx, svc, caller, args)
		},
	}
}

type invalidParamsError struct {
	msg string
}

func (e *invalidParamsError) Error() string {
	return e.msg
}

func unmarshalObject(raw json.RawMessage, dst any, allowEmpty bool) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		if allowEmpty {
			return nil
		}
		return fmt.Errorf("expected JSON object")
	}
	if trimmed[0] != '{' {
		return fmt.Errorf("expected JSON object")
	}
	return json.Unmarshal(trimmed, dst)
}

func buildToolSpecs() []toolSpec {
	specs := []toolSpec{
		makeToolSpec(Tool{
			Name:        ToolSwarmStatus,
			Description: "Read current swarm roster, workspace status, and pending delivery summary.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"swarm_id": map[string]any{
						"type":        "string",
						"description": "Optional swarm identifier; defaults to the caller-bound swarm.",
					},
				},
				"additionalProperties": false,
			},
			Annotations: &ToolAnnotations{
				ReadOnlyHint:    boolPtr(true),
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
		}, false, func(ctx context.Context, svc Service, caller CallerContext, args StatusArgs) (any, error) {
			return svc.Status(ctx, caller, args)
		}),
		makeToolSpec(Tool{
			Name:        ToolSwarmRead,
			Description: "Read shared board posts and advance the caller's read cursor.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"since": map[string]any{
						"type":        "integer",
						"minimum":     0,
						"description": "Return posts strictly after this sequence number.",
					},
					"seqs": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "integer", "minimum": 1},
						"description": "Optional specific sequence numbers to fetch.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"description": "Maximum number of posts to return.",
					},
				},
				"additionalProperties": false,
			},
			Annotations: &ToolAnnotations{
				ReadOnlyHint:    boolPtr(true),
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
		}, false, func(ctx context.Context, svc Service, caller CallerContext, args ReadArgs) (any, error) {
			return svc.Read(ctx, caller, args)
		}),
		makeToolSpec(Tool{
			Name:        ToolSwarmWait,
			Description: "Wait for a mention or swarm event after the given sequence number; returns waiting status on timeout.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"since": map[string]any{
						"type":        "integer",
						"minimum":     0,
						"description": "Wait for activity strictly after this sequence number.",
					},
					"mentions_only": map[string]any{
						"type":        "boolean",
						"description": "Wake only for posts mentioning the caller or @all.",
					},
					"timeout_sec": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"description": "Maximum seconds to wait before returning waiting status.",
					},
				},
				"required":             []string{"since"},
				"additionalProperties": false,
			},
			Annotations: &ToolAnnotations{
				ReadOnlyHint:    boolPtr(true),
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
		}, false, func(ctx context.Context, svc Service, caller CallerContext, args WaitArgs) (any, error) {
			return svc.Wait(ctx, caller, args)
		}),
		makeToolSpec(Tool{
			Name:        ToolSwarmPost,
			Description: "Append a message to the shared swarm board and trigger @mention routing.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind": map[string]any{
						"type":        "string",
						"enum":        []string{"brief", "update", "question", "blocker", "done", "verdict", "system"},
						"description": "Message category.",
					},
					"body": map[string]any{
						"type":        "string",
						"description": "Message body text.",
					},
					"mentions": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional explicit member names to notify.",
					},
					"refs": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "integer", "minimum": 1},
						"description": "Optional referenced post sequence numbers.",
					},
					"evidence": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"cmd":       map[string]any{"type": "string"},
								"target":    map[string]any{"type": "string"},
								"exit_code": map[string]any{"type": "integer"},
								"summary":   map[string]any{"type": "string"},
								"ts":        map[string]any{"type": "string"},
							},
							"required":             []string{"cmd", "exit_code"},
							"additionalProperties": false,
						},
						"description": "Raw command verification evidence attached to this post.",
					},
				},
				"required":             []string{"kind", "body"},
				"additionalProperties": false,
			},
			Annotations: &ToolAnnotations{
				ReadOnlyHint:    boolPtr(false),
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
		}, false, func(ctx context.Context, svc Service, caller CallerContext, args PostArgs) (any, error) {
			return svc.Post(ctx, caller, args)
		}),
		makeToolSpec(Tool{
			Name:        ToolSwarmAdd,
			Description: "Spawn a new worker member in the swarm (coordinator role 'lead' only).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name": map[string]any{
						"type":        "string",
						"description": "Unique member name within the swarm.",
					},
					"role": map[string]any{
						"type":        "string",
						"description": "Worker role contract (e.g., researcher, architect, engineer, reviewer, verifier).",
					},
					"engine": map[string]any{
						"type":        "string",
						"description": "CLI engine adapter id (e.g., codex, claude, agy, opencode, gemini, grok).",
					},
					"model": map[string]any{
						"type":        "string",
						"description": "Optional model override.",
					},
					"workspace": map[string]any{
						"type":        "string",
						"enum":        []string{"inherit", "worktree"},
						"description": "Workspace isolation mode.",
					},
					"brief": map[string]any{
						"type":        "string",
						"description": "Self-contained assignment brief for the worker.",
					},
				},
				"required":             []string{"name", "role", "engine", "brief"},
				"additionalProperties": false,
			},
			Annotations: &ToolAnnotations{
				ReadOnlyHint:    boolPtr(false),
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
		}, true, func(ctx context.Context, svc Service, caller CallerContext, args AddArgs) (any, error) {
			return svc.Add(ctx, caller, args)
		}),
		makeToolSpec(Tool{
			Name:        ToolSwarmSwitch,
			Description: "Switch a worker's CLI engine or model while preserving its board cursor (coordinator role 'lead' only).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name": map[string]any{
						"type":        "string",
						"description": "Target worker name.",
					},
					"engine": map[string]any{
						"type":        "string",
						"description": "Target CLI engine adapter id.",
					},
					"model": map[string]any{
						"type":        "string",
						"description": "Optional target model override.",
					},
					"reason": map[string]any{
						"type":        "string",
						"description": "Reason for switching engine or model.",
					},
				},
				"required":             []string{"name", "engine", "reason"},
				"additionalProperties": false,
			},
			Annotations: &ToolAnnotations{
				ReadOnlyHint:    boolPtr(false),
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
		}, true, func(ctx context.Context, svc Service, caller CallerContext, args SwitchArgs) (any, error) {
			return svc.Switch(ctx, caller, args)
		}),
		makeToolSpec(Tool{
			Name:        ToolSwarmLand,
			Description: "Validate and apply a worker's worktree changes onto the main workspace (coordinator role 'lead' only).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name": map[string]any{
						"type":        "string",
						"description": "Worker name whose worktree should be landed.",
					},
					"dry_run": map[string]any{
						"type":        "boolean",
						"description": "If true, validate patch application without modifying the main workspace.",
					},
				},
				"required":             []string{"name"},
				"additionalProperties": false,
			},
			Annotations: &ToolAnnotations{
				ReadOnlyHint:    boolPtr(false),
				DestructiveHint: boolPtr(true),
				OpenWorldHint:   boolPtr(false),
			},
		}, true, func(ctx context.Context, svc Service, caller CallerContext, args LandArgs) (any, error) {
			return svc.Land(ctx, caller, args)
		}),
		makeToolSpec(Tool{
			Name:        ToolSwarmKill,
			Description: "Stop a worker terminal and remove its landed worktree (coordinator role 'lead' only).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name": map[string]any{
						"type":        "string",
						"description": "Worker name to stop and clean up.",
					},
					"force": map[string]any{
						"type":        "boolean",
						"description": "If true, discard an unlanded dirty worktree instead of refusing.",
					},
				},
				"required":             []string{"name"},
				"additionalProperties": false,
			},
			Annotations: &ToolAnnotations{
				ReadOnlyHint:    boolPtr(false),
				DestructiveHint: boolPtr(true),
				OpenWorldHint:   boolPtr(false),
			},
		}, true, func(ctx context.Context, svc Service, caller CallerContext, args KillArgs) (any, error) {
			return svc.Kill(ctx, caller, args)
		}),
	}
	for _, spec := range specs {
		if !ToolNameRegex.MatchString(spec.tool.Name) {
			panic(fmt.Sprintf("mcp: invalid tool name %q (must match %s)", spec.tool.Name, ToolNameRegex.String()))
		}
	}
	return specs
}

// Tools returns a fresh copy of all registered MCP tool definitions after
// verifying each name matches ToolNameRegex.
func Tools() []Tool {
	specs := buildToolSpecs()
	out := make([]Tool, len(specs))
	for i, spec := range specs {
		t := spec.tool
		t.Annotations = cloneAnnotations(t.Annotations)
		out[i] = t
	}
	return out
}

func toolErrorResult(msg string) CallToolResult {
	return CallToolResult{
		Content: []ContentBlock{{Type: "text", Text: msg}},
		IsError: true,
	}
}

func toolSuccessResult(val any) CallToolResult {
	if val == nil {
		return CallToolResult{
			Content: []ContentBlock{{Type: "text", Text: "{}"}},
		}
	}
	encoded, err := json.Marshal(val)
	if err != nil {
		return toolErrorResult(fmt.Sprintf("marshal tool result: %v", err))
	}
	return CallToolResult{
		Content: []ContentBlock{{Type: "text", Text: string(encoded)}},
	}
}
