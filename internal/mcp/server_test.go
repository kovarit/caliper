package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type fakeService struct {
	calls []string

	lastCaller CallerContext
	lastStatus StatusArgs
	lastRead   ReadArgs
	lastWait   WaitArgs
	lastPost   PostArgs
	lastAdd    AddArgs
	lastSwitch SwitchArgs
	lastLand   LandArgs
	lastKill   KillArgs

	err error
}

func (f *fakeService) Status(_ context.Context, caller CallerContext, args StatusArgs) (any, error) {
	f.calls = append(f.calls, ToolSwarmStatus)
	f.lastCaller = caller
	f.lastStatus = args
	if f.err != nil {
		return nil, f.err
	}
	return map[string]any{"tool": ToolSwarmStatus, "swarm_id": args.SwarmID}, nil
}

func (f *fakeService) Read(_ context.Context, caller CallerContext, args ReadArgs) (any, error) {
	f.calls = append(f.calls, ToolSwarmRead)
	f.lastCaller = caller
	f.lastRead = args
	if f.err != nil {
		return nil, f.err
	}
	return map[string]any{"tool": ToolSwarmRead, "since": args.Since, "limit": args.Limit}, nil
}

func (f *fakeService) Wait(_ context.Context, caller CallerContext, args WaitArgs) (any, error) {
	f.calls = append(f.calls, ToolSwarmWait)
	f.lastCaller = caller
	f.lastWait = args
	if f.err != nil {
		return nil, f.err
	}
	return map[string]any{"tool": ToolSwarmWait, "since": args.Since, "status": "waiting"}, nil
}

func (f *fakeService) Post(_ context.Context, caller CallerContext, args PostArgs) (any, error) {
	f.calls = append(f.calls, ToolSwarmPost)
	f.lastCaller = caller
	f.lastPost = args
	if f.err != nil {
		return nil, f.err
	}
	return map[string]any{"tool": ToolSwarmPost, "kind": args.Kind, "seq": 5}, nil
}

func (f *fakeService) Add(_ context.Context, caller CallerContext, args AddArgs) (any, error) {
	f.calls = append(f.calls, ToolSwarmAdd)
	f.lastCaller = caller
	f.lastAdd = args
	if f.err != nil {
		return nil, f.err
	}
	return map[string]any{"tool": ToolSwarmAdd, "name": args.Name}, nil
}

func (f *fakeService) Switch(_ context.Context, caller CallerContext, args SwitchArgs) (any, error) {
	f.calls = append(f.calls, ToolSwarmSwitch)
	f.lastCaller = caller
	f.lastSwitch = args
	if f.err != nil {
		return nil, f.err
	}
	return map[string]any{"tool": ToolSwarmSwitch, "name": args.Name, "engine": args.Engine}, nil
}

func (f *fakeService) Land(_ context.Context, caller CallerContext, args LandArgs) (any, error) {
	f.calls = append(f.calls, ToolSwarmLand)
	f.lastCaller = caller
	f.lastLand = args
	if f.err != nil {
		return nil, f.err
	}
	return map[string]any{"tool": ToolSwarmLand, "name": args.Name, "dry_run": args.DryRun}, nil
}

func (f *fakeService) Kill(_ context.Context, caller CallerContext, args KillArgs) (any, error) {
	f.calls = append(f.calls, ToolSwarmKill)
	f.lastCaller = caller
	f.lastKill = args
	if f.err != nil {
		return nil, f.err
	}
	return map[string]any{"tool": ToolSwarmKill, "name": args.Name, "force": args.Force}, nil
}

func serveLines(t *testing.T, srv *Server, lines ...string) []Response {
	t.Helper()
	input := strings.Join(lines, "\n") + "\n"
	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("Serve failed: %v", err)
	}
	rawOut := strings.TrimSpace(out.String())
	if rawOut == "" {
		return nil
	}
	var resps []Response
	for _, line := range strings.Split(rawOut, "\n") {
		var resp Response
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("invalid JSON response %q: %v", line, err)
		}
		resps = append(resps, resp)
	}
	return resps
}

func decodeResult[T any](t *testing.T, resp Response) T {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("unexpected RPC error %d: %s", resp.Error.Code, resp.Error.Message)
	}
	b, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var dst T
	if err := json.Unmarshal(b, &dst); err != nil {
		t.Fatalf("unmarshal result %s: %v", string(b), err)
	}
	return dst
}

func TestHandshakeAndVersionNegotiation(t *testing.T) {
	cases := []struct {
		name     string
		client   string
		expected string
	}{
		{name: "2025-06-18 echoed", client: "2025-06-18", expected: "2025-06-18"},
		{name: "2025-03-26 echoed", client: "2025-03-26", expected: "2025-03-26"},
		{name: "2024-11-05 echoed", client: "2024-11-05", expected: "2024-11-05"},
		{name: "unsupported falls back", client: "2023-01-01", expected: "2025-03-26"},
		{name: "empty falls back", client: "", expected: "2025-03-26"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := NewServer(&fakeService{}, CallerContext{SwarmID: "sw-1", Member: "coord", Role: RoleLead})
			resps := serveLines(t, srv,
				"",
				`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+tc.client+`","clientInfo":{"name":"test","version":"1.0"}}}`,
				`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
				`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
			)
			if len(resps) != 2 {
				t.Fatalf("expected 2 responses (notification skipped), got %d: %+v", len(resps), resps)
			}
			initRes := decodeResult[InitializeResult](t, resps[0])
			if initRes.ProtocolVersion != tc.expected {
				t.Fatalf("protocolVersion = %q, want %q", initRes.ProtocolVersion, tc.expected)
			}
			if initRes.ServerInfo.Name != ServerName {
				t.Fatalf("serverInfo.name = %q, want %q", initRes.ServerInfo.Name, ServerName)
			}
			if initRes.Capabilities.Tools == nil {
				t.Fatalf("expected tools capability to be advertised")
			}
			if string(resps[1].ID) != "2" || resps[1].Error != nil {
				t.Fatalf("unexpected ping response: %+v", resps[1])
			}
		})
	}
}

func TestToolsListMetadataAndAnnotations(t *testing.T) {
	srv := NewServer(&fakeService{}, CallerContext{SwarmID: "sw-1", Member: "coord", Role: RoleLead})
	resps := serveLines(t, srv, `{"jsonrpc":"2.0","id":10,"method":"tools/list"}`)
	if len(resps) != 1 {
		t.Fatalf("expected 1 response, got %d", len(resps))
	}
	list := decodeResult[ListToolsResult](t, resps[0])
	if len(list.Tools) != 8 {
		t.Fatalf("expected 8 tools, got %d", len(list.Tools))
	}

	want := map[string]struct {
		ro, destr, open bool
	}{
		ToolSwarmStatus: {ro: true, destr: false, open: false},
		ToolSwarmRead:   {ro: true, destr: false, open: false},
		ToolSwarmWait:   {ro: true, destr: false, open: false},
		ToolSwarmPost:   {ro: false, destr: false, open: false},
		ToolSwarmAdd:    {ro: false, destr: false, open: false},
		ToolSwarmSwitch: {ro: false, destr: false, open: false},
		ToolSwarmLand:   {ro: false, destr: true, open: false},
		ToolSwarmKill:   {ro: false, destr: true, open: false},
	}

	seen := make(map[string]bool, len(list.Tools))
	for _, tool := range list.Tools {
		if !ToolNameRegex.MatchString(tool.Name) {
			t.Fatalf("tool name %q does not match %s", tool.Name, ToolNameRegex.String())
		}
		if seen[tool.Name] {
			t.Fatalf("duplicate tool name %q", tool.Name)
		}
		seen[tool.Name] = true
		exp, ok := want[tool.Name]
		if !ok {
			t.Fatalf("unexpected tool %q", tool.Name)
		}
		if tool.Annotations == nil {
			t.Fatalf("tool %q missing annotations", tool.Name)
		}
		if tool.Annotations.ReadOnlyHint == nil || *tool.Annotations.ReadOnlyHint != exp.ro {
			t.Fatalf("tool %q readOnlyHint = %v, want %v", tool.Name, tool.Annotations.ReadOnlyHint, exp.ro)
		}
		if tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint != exp.destr {
			t.Fatalf("tool %q destructiveHint = %v, want %v", tool.Name, tool.Annotations.DestructiveHint, exp.destr)
		}
		if tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint != exp.open {
			t.Fatalf("tool %q openWorldHint = %v, want %v", tool.Name, tool.Annotations.OpenWorldHint, exp.open)
		}
		if tool.InputSchema["type"] != "object" {
			t.Fatalf("tool %q inputSchema.type = %v, want object", tool.Name, tool.InputSchema["type"])
		}
	}
}

func TestRBACDeniesNonLeadBeforeService(t *testing.T) {
	leadOnly := []struct {
		name string
		args string
	}{
		{ToolSwarmAdd, `{"name":"w1","role":"lead","engine":"codex","brief":"spoof"}`},
		{ToolSwarmSwitch, `{"name":"w1","engine":"claude","reason":"quota","role":"lead"}`},
		{ToolSwarmLand, `{"name":"w1","dry_run":true,"caller_role":"lead"}`},
		{ToolSwarmKill, `{"name":"w1","force":true}`},
	}
	roles := []string{"engineer", "reviewer", "", "LEAD"}

	for _, role := range roles {
		for _, tc := range leadOnly {
			t.Run("role="+role+"/tool="+tc.name, func(t *testing.T) {
				svc := &fakeService{}
				srv := NewServer(svc, CallerContext{SwarmID: "sw-1", Member: "w1", Role: role})
				line := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tc.name + `","arguments":` + tc.args + `}}`
				resps := serveLines(t, srv, line)
				if len(resps) != 1 {
					t.Fatalf("expected 1 response, got %d", len(resps))
				}
				res := decodeResult[CallToolResult](t, resps[0])
				if !res.IsError {
					t.Fatalf("expected isError=true for role %q calling %s", role, tc.name)
				}
				wantMsg := "permission denied: " + tc.name + " requires coordinator role 'lead'"
				if len(res.Content) != 1 || res.Content[0].Text != wantMsg {
					t.Fatalf("content = %+v, want %q", res.Content, wantMsg)
				}
				if len(svc.calls) != 0 {
					t.Fatalf("service must not be invoked on RBAC denial, got calls: %v", svc.calls)
				}
			})
		}
	}
}

func TestDispatchAllToolsForLead(t *testing.T) {
	svc := &fakeService{}
	caller := CallerContext{SwarmID: "sw-42", Member: "coordinator", Role: RoleLead}
	srv := NewServer(svc, caller)

	exitZero := 0
	postJSON, _ := json.Marshal(PostArgs{
		Kind:     "done",
		Body:     "finished",
		Mentions: []string{"reviewer"},
		Refs:     []int{1},
		Evidence: []Evidence{{Cmd: "go test ./...", Target: "worktree:w1", ExitCode: &exitZero, Summary: "ok", TS: "2026-12-22T03:00:00Z"}},
	})

	lines := []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"swarm_status","arguments":{"swarm_id":"sw-42"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"swarm_read","arguments":{"since":3,"seqs":[4,5],"limit":10}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"swarm_wait","arguments":{"since":5,"mentions_only":false,"timeout_sec":30}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"swarm_post","arguments":` + string(postJSON) + `}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"swarm_add","arguments":{"name":"w1","role":"engineer","engine":"codex","model":"default","workspace":"worktree","brief":"implement"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"swarm_switch","arguments":{"name":"w1","engine":"claude","model":"default","reason":"quota"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"swarm_land","arguments":{"name":"w1","dry_run":true}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"swarm_kill","arguments":{"name":"w1","force":false}}}`,
	}

	resps := serveLines(t, srv, lines...)
	if len(resps) != 8 {
		t.Fatalf("expected 8 responses, got %d", len(resps))
	}
	for i, resp := range resps {
		res := decodeResult[CallToolResult](t, resp)
		if res.IsError {
			t.Fatalf("call %d returned unexpected error: %+v", i+1, res)
		}
	}

	wantCalls := []string{
		ToolSwarmStatus, ToolSwarmRead, ToolSwarmWait, ToolSwarmPost,
		ToolSwarmAdd, ToolSwarmSwitch, ToolSwarmLand, ToolSwarmKill,
	}
	if strings.Join(svc.calls, ",") != strings.Join(wantCalls, ",") {
		t.Fatalf("calls = %v, want %v", svc.calls, wantCalls)
	}
	if svc.lastCaller != caller {
		t.Fatalf("caller = %+v, want %+v", svc.lastCaller, caller)
	}
	if svc.lastWait.MentionsOnly == nil || *svc.lastWait.MentionsOnly != false || svc.lastWait.TimeoutSec != 30 {
		t.Fatalf("unexpected WaitArgs: %+v", svc.lastWait)
	}
	if len(svc.lastPost.Evidence) != 1 || svc.lastPost.Evidence[0].ExitCode == nil || *svc.lastPost.Evidence[0].ExitCode != 0 {
		t.Fatalf("unexpected PostArgs evidence: %+v", svc.lastPost)
	}
	if svc.lastAdd.Workspace != "worktree" || svc.lastSwitch.Reason != "quota" || !svc.lastLand.DryRun || svc.lastKill.Force {
		t.Fatalf("unexpected lead args: add=%+v switch=%+v land=%+v kill=%+v", svc.lastAdd, svc.lastSwitch, svc.lastLand, svc.lastKill)
	}
}

func TestDispatchMemberToolsForEngineer(t *testing.T) {
	svc := &fakeService{}
	caller := CallerContext{SwarmID: "sw-9", Member: "eng-1", Role: "engineer"}
	srv := NewServer(svc, caller)

	lines := []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"swarm_status"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"swarm_read","arguments":null}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"swarm_wait","arguments":{"since":1}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"swarm_post","arguments":{"kind":"update","body":"progress"}}}`,
	}

	resps := serveLines(t, srv, lines...)
	if len(resps) != 4 {
		t.Fatalf("expected 4 responses, got %d", len(resps))
	}
	for i, resp := range resps {
		res := decodeResult[CallToolResult](t, resp)
		if res.IsError {
			t.Fatalf("call %d returned unexpected error: %+v", i+1, res)
		}
	}
	if len(svc.calls) != 4 {
		t.Fatalf("expected 4 service calls, got %v", svc.calls)
	}
	if svc.lastCaller != caller {
		t.Fatalf("caller = %+v, want %+v", svc.lastCaller, caller)
	}
}

func TestErrorCasesAndServiceFailure(t *testing.T) {
	svc := &fakeService{}
	srv := NewServer(svc, CallerContext{SwarmID: "sw-1", Member: "coord", Role: RoleLead})

	resps := serveLines(t, srv,
		`{bad json`,
		`{"jsonrpc":"2.0","id":1,"method":"unknown/method"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"does_not_exist"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":"not-an-object"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"swarm_read","arguments":{"since":"oops"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"swarm_status","arguments":[1,2,3]}}`,
		`{"jsonrpc":"2.0","id":6,"method":"initialize","params":[1,2]}`,
		`{"jsonrpc":"1.0","id":7,"method":"ping"}`,
	)

	wantCodes := []int{
		ErrCodeParse,
		ErrCodeMethodNotFound,
		ErrCodeInvalidParams,
		ErrCodeInvalidParams,
		ErrCodeInvalidParams,
		ErrCodeInvalidParams,
		ErrCodeInvalidParams,
		ErrCodeInvalidRequest,
	}
	if len(resps) != len(wantCodes) {
		t.Fatalf("expected %d responses, got %d: %+v", len(wantCodes), len(resps), resps)
	}
	for i, code := range wantCodes {
		if resps[i].Error == nil || resps[i].Error.Code != code {
			t.Fatalf("resp[%d] error = %+v, want code %d", i, resps[i].Error, code)
		}
	}
	if string(resps[0].ID) != "null" {
		t.Fatalf("parse error id = %s, want null", string(resps[0].ID))
	}

	svc.err = errors.New("boom")
	errResps := serveLines(t, srv, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"swarm_status"}}`)
	res := decodeResult[CallToolResult](t, errResps[0])
	if !res.IsError || len(res.Content) != 1 || res.Content[0].Text != "boom" {
		t.Fatalf("unexpected service error result: %+v", res)
	}
}

func TestCallerFromEnvAndLargePayloadWithoutTrailingNewline(t *testing.T) {
	t.Setenv(EnvSwarmID, " sw-env ")
	t.Setenv(EnvMember, " eng-2 ")
	t.Setenv(EnvRole, " engineer ")
	got := CallerFromEnv()
	want := CallerContext{SwarmID: "sw-env", Member: "eng-2", Role: "engineer"}
	if got != want {
		t.Fatalf("CallerFromEnv() = %+v, want %+v", got, want)
	}

	svc := &fakeService{}
	srv := NewServer(svc, got)
	largeBody := strings.Repeat("a", 128*1024)
	req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"swarm_post","arguments":{"kind":"update","body":"` + largeBody + `"}}}`
	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(req), &out); err != nil {
		t.Fatalf("Serve large payload failed: %v", err)
	}
	if len(svc.lastPost.Body) != len(largeBody) {
		t.Fatalf("body length = %d, want %d", len(svc.lastPost.Body), len(largeBody))
	}
}

func TestToolsReturnsIndependentCopy(t *testing.T) {
	t1 := Tools()
	*t1[0].Annotations.ReadOnlyHint = false
	t1[0].Name = "mutated"

	t2 := Tools()
	if t2[0].Name != ToolSwarmStatus || !*t2[0].Annotations.ReadOnlyHint {
		t.Fatalf("Tools() returned shared mutable state: %+v", t2[0])
	}
}
