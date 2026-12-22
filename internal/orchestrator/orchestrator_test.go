package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kovarit/caliper/internal/adapter"
	"github.com/kovarit/caliper/internal/board"
	"github.com/kovarit/caliper/internal/hc"
	"github.com/kovarit/caliper/internal/mcp"
)

type mockHC struct {
	mu      sync.Mutex
	nextID  int
	runs    []hc.RunParams
	kills   []string
	rms     []string
	puts    []mockPut
	terms   map[string]hc.Terminal
	putBase string
}

type mockPut struct {
	Terminal string
	Name     string
	Data     []byte
	Path     string
}

func newMockHC(putBase string) *mockHC {
	return &mockHC{
		terms:   make(map[string]hc.Terminal),
		putBase: putBase,
	}
}

func (m *mockHC) Hello(context.Context, hc.HelloParams) (hc.HelloResult, error) {
	return hc.HelloResult{Version: "0.1.23", Protocol: "1.3.2", Session: "default"}, nil
}

func (m *mockHC) TerminalRun(_ context.Context, params hc.RunParams) (hc.RunResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	addr := fmt.Sprintf("t%d", m.nextID)
	m.runs = append(m.runs, params)
	m.terms[addr] = hc.Terminal{
		Address: addr,
		Argv:    append([]string(nil), params.Argv...),
		Cwd:     params.Cwd,
		Labels:  params.Labels,
		Name:    params.Name,
		State:   "running",
	}
	return hc.RunResult{
		Address: addr,
		Argv:    params.Argv,
		Cwd:     params.Cwd,
		Labels:  params.Labels,
		Name:    params.Name,
		State:   "running",
	}, nil
}

func (m *mockHC) TerminalList(_ context.Context, _ hc.ListParams) (hc.ListResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]hc.Terminal, 0, len(m.terms))
	for _, t := range m.terms {
		out = append(out, t)
	}
	return hc.ListResult{Terminals: out}, nil
}

func (m *mockHC) TerminalGet(_ context.Context, params hc.GetParams) (hc.Terminal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.terms[params.Terminal]
	if !ok {
		return hc.Terminal{}, fmt.Errorf("terminal not found: %s", params.Terminal)
	}
	return t, nil
}

func (m *mockHC) TerminalKill(_ context.Context, params hc.KillParams) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.kills = append(m.kills, params.Terminal)
	if t, ok := m.terms[params.Terminal]; ok {
		t.State = "finished"
		m.terms[params.Terminal] = t
	}
	return nil
}

func (m *mockHC) TerminalRm(_ context.Context, params hc.RmParams) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rms = append(m.rms, params.Terminal)
	delete(m.terms, params.Terminal)
	return nil
}

func (m *mockHC) TerminalLabel(_ context.Context, params hc.LabelParams) (hc.Terminal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.terms[params.Terminal]
	if t.Labels == nil {
		t.Labels = map[string]string{}
	}
	for k, v := range params.Labels {
		t.Labels[k] = v
	}
	m.terms[params.Terminal] = t
	return t, nil
}

func (m *mockHC) TerminalSend(context.Context, hc.SendParams) (hc.SendResult, error) {
	return hc.SendResult{Sent: true}, nil
}

func (m *mockHC) TerminalWait(context.Context, hc.WaitParams) (hc.WaitResult, error) {
	return hc.WaitResult{TimedOut: true}, nil
}

func (m *mockHC) TerminalRead(context.Context, hc.ReadParams) (hc.ReadResult, error) {
	return hc.ReadResult{}, nil
}

func (m *mockHC) TerminalPut(_ context.Context, terminal, name string, data []byte) (hc.PutResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	path := filepath.Join(m.putBase, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return hc.PutResult{}, err
	}
	m.puts = append(m.puts, mockPut{
		Terminal: terminal,
		Name:     name,
		Data:     append([]byte(nil), data...),
		Path:     path,
	})
	return hc.PutResult{Path: path, Size: int64(len(data))}, nil
}

func (m *mockHC) TemplatesList(context.Context) (hc.TemplatesResult, error) {
	return hc.TemplatesResult{}, nil
}

func (m *mockHC) SubscribeEvents(context.Context, hc.SubscribeParams) (<-chan hc.EventFrame, error) {
	ch := make(chan hc.EventFrame)
	close(ch)
	return ch, nil
}

func (m *mockHC) Close() error { return nil }

func initGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init")
	run("config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "app.txt")
	run("commit", "-m", "init")
	return dir
}

func TestEndToEndSwarmLifecycle(t *testing.T) {
	ctx := context.Background()
	repo := initGitRepo(t)
	stateRoot := filepath.Join(t.TempDir(), "swarms")
	wtBase := filepath.Join(t.TempDir(), "wt")
	putDir := t.TempDir()
	fakeHC := newMockHC(putDir)

	var appCalls [][]string
	orch := New(Options{
		StateRoot:    stateRoot,
		HC:           fakeHC,
		Registry:     adapter.NewRegistry(nil),
		SelfBinary:   "/usr/local/bin/caliper",
		WorktreeBase: wtBase,
		WaitPoll:     10 * time.Millisecond,
		ExecApp: func(_ context.Context, argv []string) error {
			appCalls = append(appCalls, argv)
			return nil
		},
	})

	// 1. Init swarm and verify supervisor launch.
	initRes, err := orch.Init(ctx, InitArgs{
		Title:        "Lifecycle Test",
		RepoDir:      repo,
		LeadEngine:   "codex",
		LeadTerminal: "t-lead",
	})
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	if initRes.SupervisorTerminal == "" {
		t.Fatal("expected supervisor terminal to be recorded")
	}
	if len(fakeHC.runs) != 1 {
		t.Fatalf("expected 1 TerminalRun for supervisor, got %d", len(fakeHC.runs))
	}
	supRun := fakeHC.runs[0]
	if !supRun.OutliveParent || !supRun.NoNotify {
		t.Fatalf("supervisor must set OutliveParent=true and NoNotify=true, got %+v", supRun)
	}
	if supRun.Labels[labelSwarm] != initRes.SwarmID || supRun.Labels[labelSupervisor] != "1" {
		t.Fatalf("unexpected supervisor labels: %+v", supRun.Labels)
	}
	if len(supRun.Argv) < 4 || supRun.Argv[1] != "supervise" || supRun.Argv[2] != "--swarm" {
		t.Fatalf("unexpected supervisor argv: %v", supRun.Argv)
	}

	leadCaller := mcp.CallerContext{SwarmID: initRes.SwarmID, Member: "coordinator", Role: mcp.RoleLead}

	// 2. Add engineer with worktree on claude (ephemeral MCP config).
	addEngAny, err := orch.Add(ctx, leadCaller, mcp.AddArgs{
		Name:      "impl1",
		Role:      "engineer",
		Engine:    "claude",
		Workspace: "worktree",
		Brief:     "Update app.txt and add new.txt",
	})
	if err != nil {
		t.Fatalf("Add engineer failed: %v", err)
	}
	addEng := addEngAny.(AddResult)
	if addEng.Member.WorktreePath == "" {
		t.Fatal("expected worktree path for engineer")
	}
	if addEng.MCPConfigPath == "" {
		t.Fatal("expected ephemeral MCP config for claude")
	}
	if _, err := os.Stat(addEng.MCPConfigPath); err != nil {
		t.Fatalf("expected ephemeral MCP config file to exist: %v", err)
	}
	var mcpCfg map[string]any
	cfgBytes, _ := os.ReadFile(addEng.MCPConfigPath)
	if err := json.Unmarshal(cfgBytes, &mcpCfg); err != nil {
		t.Fatalf("invalid ephemeral mcp config json: %v", err)
	}
	engRun := fakeHC.runs[1]
	if !engRun.OutliveParent {
		t.Fatal("expected OutliveParent=true for worktree worker")
	}
	if engRun.Env[mcp.EnvSwarmID] != initRes.SwarmID || engRun.Env[mcp.EnvMember] != "impl1" || engRun.Env[mcp.EnvRole] != "engineer" {
		t.Fatalf("unexpected worker env: %+v", engRun.Env)
	}
	if !strings.Contains(addEng.Post.Body, "You are the engineer.") {
		t.Fatalf("expected embedded engineer role contract in brief, got: %s", addEng.Post.Body)
	}

	// 3. Engineer edits tracked file + creates untracked file, posts done with evidence.
	if err := os.WriteFile(filepath.Join(addEng.Member.WorktreePath, "app.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(addEng.Member.WorktreePath, "new.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	engCaller := mcp.CallerContext{SwarmID: initRes.SwarmID, Member: "impl1", Role: "engineer"}
	exitZero := 0
	postAny, err := orch.Post(ctx, engCaller, mcp.PostArgs{
		Kind: board.KindDone,
		Body: "@coordinator finished changes",
		Evidence: []mcp.Evidence{{
			Cmd:      "go test ./...",
			Target:   "worktree:impl1",
			ExitCode: &exitZero,
			Summary:  "ok",
			TS:       time.Now().UTC().Format(time.RFC3339),
		}},
	})
	if err != nil {
		t.Fatalf("Post failed: %v", err)
	}
	donePost := postAny.(board.Post)

	// 4. Non-lead cannot call Kill/Add.
	if _, err := orch.Kill(ctx, engCaller, mcp.KillArgs{Name: "impl1"}); err == nil {
		t.Fatal("expected permission error when non-lead calls Kill")
	}

	// 5. Dirty worktree kill refusal must preserve member and terminal.
	if _, err := orch.Kill(ctx, leadCaller, mcp.KillArgs{Name: "impl1", Force: false}); err == nil {
		t.Fatal("expected Kill(force=false) to refuse dirty unlanded worktree")
	}
	if len(fakeHC.kills) != 0 {
		t.Fatalf("dirty Kill must not kill terminal, got kills=%v", fakeHC.kills)
	}

	// 6. Close(force=false) must also refuse while dirty worktree exists.
	if _, err := orch.Close(ctx, CloseArgs{SwarmID: initRes.SwarmID, Force: false}); err == nil {
		t.Fatal("expected Close(force=false) to refuse dirty unlanded worktree")
	}

	// 7. Land engineer changes (dry-run then real).
	dryAny, err := orch.Land(ctx, leadCaller, mcp.LandArgs{Name: "impl1", DryRun: true})
	if err != nil {
		t.Fatalf("Land dry-run failed: %v", err)
	}
	if dryAny == nil {
		t.Fatal("expected LandResult")
	}
	if _, err := os.Stat(filepath.Join(repo, "new.txt")); !os.IsNotExist(err) {
		t.Fatal("dry-run Land must not create new.txt in main repo")
	}
	if _, err := orch.Land(ctx, leadCaller, mcp.LandArgs{Name: "impl1", DryRun: false}); err != nil {
		t.Fatalf("Land failed: %v", err)
	}
	gotApp, err := os.ReadFile(filepath.Join(repo, "app.txt"))
	if err != nil || string(gotApp) != "v2\n" {
		t.Fatalf("expected app.txt=v2, got %q (err=%v)", string(gotApp), err)
	}
	gotNew, err := os.ReadFile(filepath.Join(repo, "new.txt"))
	if err != nil || string(gotNew) != "hello\n" {
		t.Fatalf("expected new.txt=hello, got %q (err=%v)", string(gotNew), err)
	}

	// 8. Add agy reviewer (NoShellInReadonly=true) -> must bundle diff and call TerminalPut.
	addRevAny, err := orch.Add(ctx, leadCaller, mcp.AddArgs{
		Name:      "rev1",
		Role:      "reviewer",
		Engine:    "agy",
		Workspace: "inherit",
		Brief:     "Review the landed changes.",
	})
	if err != nil {
		t.Fatalf("Add reviewer failed: %v", err)
	}
	addRev := addRevAny.(AddResult)
	if addRev.DiffPath == "" {
		t.Fatal("expected DiffPath for no-shell readonly agy reviewer")
	}
	if !strings.Contains(addRev.Post.Body, addRev.DiffPath) {
		t.Fatalf("expected diff path %q inside reviewer brief", addRev.DiffPath)
	}
	if len(fakeHC.puts) != 1 || !strings.Contains(string(fakeHC.puts[0].Data), "new.txt") {
		t.Fatalf("expected review diff put containing new.txt, got puts=%d", len(fakeHC.puts))
	}

	// 9. Advance reviewer's read cursor, then Switch rev1 -> codex preserving last_read_seq.
	revCaller := mcp.CallerContext{SwarmID: initRes.SwarmID, Member: "rev1", Role: "reviewer"}
	if _, err := orch.Read(ctx, revCaller, mcp.ReadArgs{Since: 0}); err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	switchedAny, err := orch.Switch(ctx, leadCaller, mcp.SwitchArgs{
		Name:   "rev1",
		Engine: "codex",
		Model:  "o3",
		Reason: "quota exhausted",
	})
	if err != nil {
		t.Fatalf("Switch failed: %v", err)
	}
	switched := switchedAny.(board.Member)
	if switched.Engine != "codex" || switched.Model != "o3" {
		t.Fatalf("unexpected switched member: %+v", switched)
	}
	if switched.LastReadSeq < donePost.Seq {
		t.Fatalf("expected Switch to preserve LastReadSeq >= %d, got %d", donePost.Seq, switched.LastReadSeq)
	}

	// 10. OpenUI calls ExecApp hook with exact single JSON payload (no mixed --flag).
	uiRes, err := orch.OpenUI(ctx, UIArgs{SwarmID: initRes.SwarmID})
	if err != nil || !uiRes.Opened || len(appCalls) != 1 {
		t.Fatalf("OpenUI failed: res=%+v err=%v calls=%v", uiRes, err, appCalls)
	}
	if len(appCalls[0]) != 4 || appCalls[0][0] != "herdr-app" || appCalls[0][1] != "do" || appCalls[0][2] != "pane.split" {
		t.Fatalf("unexpected herdr-app argv: %v", appCalls[0])
	}
	var payload struct {
		Direction string            `json:"direction"`
		Mod       string            `json:"mod"`
		Props     map[string]string `json:"props"`
	}
	if err := json.Unmarshal([]byte(appCalls[0][3]), &payload); err != nil {
		t.Fatalf("invalid herdr-app JSON payload %q: %v", appCalls[0][3], err)
	}
	if payload.Direction != "right" || payload.Mod != "caliper-swarm" || payload.Props["swarmDir"] != initRes.SwarmDir {
		t.Fatalf("unexpected herdr-app payload: %+v (want swarmDir=%q)", payload, initRes.SwarmDir)
	}

	// 11. Kill engineer with force=true (since worktree still has uncommitted edits that were landed via patch).
	if _, err := orch.Kill(ctx, leadCaller, mcp.KillArgs{Name: "impl1", Force: true}); err != nil {
		t.Fatalf("Kill(force=true) failed: %v", err)
	}
	if _, err := os.Stat(addEng.MCPConfigPath); !os.IsNotExist(err) {
		t.Fatal("expected ephemeral MCP config to be removed on Kill")
	}

	// 12. Close swarm cleanly (stops reviewer + supervisor).
	closeRes, err := orch.Close(ctx, CloseArgs{SwarmID: initRes.SwarmID, Reason: "done"})
	if err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if closeRes.Status != board.StatusClosed {
		t.Fatalf("expected closed status, got %s", closeRes.Status)
	}

	// Verify events recorded worktree_landed, member_switched, swarm_closed.
	store, err := board.OpenDir(initRes.SwarmDir)
	if err != nil {
		t.Fatal(err)
	}
	events, err := store.ReadEvents(0)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, ev := range events {
		seen[ev.Type] = true
	}
	for _, want := range []string{board.EventSwarmInit, board.EventWorktreeLanded, board.EventMemberSwitched, board.EventMemberKilled, board.EventSwarmClosed} {
		if !seen[want] {
			t.Fatalf("expected event %q in events.jsonl, got %v", want, seen)
		}
	}
}

func TestWaitAndMCPFallbackAndGeminiCmdShim(t *testing.T) {
	ctx := context.Background()
	repo := initGitRepo(t)
	stateRoot := filepath.Join(t.TempDir(), "swarms")
	putDir := t.TempDir()
	fakeHC := newMockHC(putDir)

	// Override gemini binary to a .cmd shim so multiline brief staging triggers on Linux too.
	reg := adapter.NewRegistry(map[string]adapter.Override{
		"gemini": {Binary: "gemini.cmd"},
	})
	orch := New(Options{
		StateRoot: stateRoot,
		HC:        fakeHC,
		Registry:  reg,
		WaitPoll:  10 * time.Millisecond,
	})

	initRes, err := orch.Init(ctx, InitArgs{
		Title:        "Fallback Test",
		RepoDir:      repo,
		NoSupervisor: true,
	})
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	lead := mcp.CallerContext{SwarmID: initRes.SwarmID, Member: "coordinator", Role: mcp.RoleLead}

	addAny, err := orch.Add(ctx, lead, mcp.AddArgs{
		Name:   "gem1",
		Role:   "researcher",
		Engine: "gemini",
		Brief:  "Line one\nLine two",
	})
	if err != nil {
		t.Fatalf("Add gemini failed: %v", err)
	}
	addRes := addAny.(AddResult)
	if len(fakeHC.puts) != 1 || fakeHC.puts[0].Name != "gem1-brief.md" {
		t.Fatalf("expected multiline gemini .cmd brief to be staged via TerminalPut, got %+v", fakeHC.puts)
	}
	runArgv := strings.Join(fakeHC.runs[0].Argv, " ")
	if strings.ContainsAny(runArgv, "\r\n") {
		t.Fatalf("gemini .cmd argv must not contain CR/LF: %q", runArgv)
	}

	// Reading/posting on non-OSC-7501 adapter records mcp_fallback status hint.
	gemCaller := mcp.CallerContext{SwarmID: initRes.SwarmID, Member: "gem1", Role: "researcher"}
	if _, err := orch.Read(ctx, gemCaller, mcp.ReadArgs{Since: 0}); err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	store, err := board.OpenDir(initRes.SwarmDir)
	if err != nil {
		t.Fatal(err)
	}
	roster, err := store.GetRoster()
	if err != nil {
		t.Fatal(err)
	}
	if roster.Members["gem1"].StatusSource != statusSourceMCPFallback {
		t.Fatalf("expected mcp_fallback status source for gemini, got %q", roster.Members["gem1"].StatusSource)
	}

	// Wait timeout returns status="waiting" without error.
	waitAny, err := orch.Wait(ctx, gemCaller, mcp.WaitArgs{Since: addRes.Post.Seq, TimeoutSec: 1})
	if err != nil {
		t.Fatalf("Wait timeout should not error: %v", err)
	}
	waitRes := waitAny.(WaitResult)
	if waitRes.Status != "waiting" || !waitRes.TimedOut {
		t.Fatalf("expected waiting+timed_out, got %+v", waitRes)
	}

	// Wait matches mention arriving concurrently.
	go func() {
		time.Sleep(30 * time.Millisecond)
		_, _ = orch.Post(ctx, lead, mcp.PostArgs{Kind: board.KindUpdate, Body: "@gem1 ping"})
	}()
	matchedAny, err := orch.Wait(ctx, gemCaller, mcp.WaitArgs{Since: addRes.Post.Seq, TimeoutSec: 2})
	if err != nil {
		t.Fatalf("Wait match failed: %v", err)
	}
	matched := matchedAny.(WaitResult)
	if matched.Status != "matched" || len(matched.Posts) != 1 {
		t.Fatalf("expected 1 matched post, got %+v", matched)
	}
}

func TestEphemeralMCPCrossProcessCleanupAndStartError(t *testing.T) {
	ctx := context.Background()
	repo := initGitRepo(t)
	stateRoot := filepath.Join(t.TempDir(), "swarms")
	putDir := t.TempDir()
	fakeHC := newMockHC(putDir)

	newOrch := func() *Orchestrator {
		return New(Options{
			StateRoot:  stateRoot,
			HC:         fakeHC,
			Registry:   adapter.NewRegistry(nil),
			SelfBinary: "/usr/local/bin/caliper",
			WaitPoll:   10 * time.Millisecond,
		})
	}

	// Start with claude lead creates a deterministic ephemeral MCP config.
	orchA := newOrch()
	startRes, err := orchA.Start(ctx, StartArgs{
		Lead:  "claude",
		Cwd:   repo,
		Title: "Cross-Process Cleanup",
		NoUI:  true,
	})
	if err != nil {
		t.Fatalf("Start claude failed: %v", err)
	}
	leadCfg := filepath.Join(os.TempDir(), fmt.Sprintf("caliper-mcp-%s-%s.json", startRes.Swarm.SwarmID, startRes.Swarm.Coordinator))
	t.Cleanup(func() { _ = os.Remove(leadCfg) })
	if _, err := os.Stat(leadCfg); err != nil {
		t.Fatalf("expected deterministic lead mcp config %s to exist: %v", leadCfg, err)
	}
	leadCaller := mcp.CallerContext{SwarmID: startRes.Swarm.SwarmID, Member: startRes.Swarm.Coordinator, Role: mcp.RoleLead}

	// Add three claude workers to exercise Switch, Kill, and Close from fresh Orchestrator instances.
	addClaude := func(name string) AddResult {
		t.Helper()
		resAny, err := orchA.Add(ctx, leadCaller, mcp.AddArgs{
			Name:   name,
			Role:   "researcher",
			Engine: "claude",
			Brief:  "Research task",
		})
		if err != nil {
			t.Fatalf("Add %s failed: %v", name, err)
		}
		res := resAny.(AddResult)
		wantCfg := filepath.Join(os.TempDir(), fmt.Sprintf("caliper-mcp-%s-%s.json", startRes.Swarm.SwarmID, name))
		if res.MCPConfigPath != wantCfg {
			t.Fatalf("expected deterministic mcp config %q, got %q", wantCfg, res.MCPConfigPath)
		}
		t.Cleanup(func() { _ = os.Remove(res.MCPConfigPath) })
		if _, err := os.Stat(res.MCPConfigPath); err != nil {
			t.Fatalf("expected mcp config %s to exist: %v", res.MCPConfigPath, err)
		}
		return res
	}
	wSwitch := addClaude("w-switch")
	wKill := addClaude("w-kill")
	wClose := addClaude("w-close")

	// Fresh Orchestrator instance has empty in-memory mcpConfigs map.
	orchB := newOrch()
	if _, err := orchB.Switch(ctx, leadCaller, mcp.SwitchArgs{Name: "w-switch", Engine: "codex", Reason: "test"}); err != nil {
		t.Fatalf("cross-process Switch failed: %v", err)
	}
	if _, err := os.Stat(wSwitch.MCPConfigPath); !os.IsNotExist(err) {
		t.Fatalf("expected cross-process Switch to remove %s, err=%v", wSwitch.MCPConfigPath, err)
	}

	orchC := newOrch()
	if _, err := orchC.Kill(ctx, leadCaller, mcp.KillArgs{Name: "w-kill"}); err != nil {
		t.Fatalf("cross-process Kill failed: %v", err)
	}
	if _, err := os.Stat(wKill.MCPConfigPath); !os.IsNotExist(err) {
		t.Fatalf("expected cross-process Kill to remove %s, err=%v", wKill.MCPConfigPath, err)
	}

	orchD := newOrch()
	if _, err := orchD.Close(ctx, CloseArgs{SwarmID: startRes.Swarm.SwarmID, Reason: "cleanup"}); err != nil {
		t.Fatalf("cross-process Close failed: %v", err)
	}
	if _, err := os.Stat(wClose.MCPConfigPath); !os.IsNotExist(err) {
		t.Fatalf("expected cross-process Close to remove %s, err=%v", wClose.MCPConfigPath, err)
	}
	if _, err := os.Stat(leadCfg); !os.IsNotExist(err) {
		t.Fatalf("expected cross-process Close to remove lead config %s, err=%v", leadCfg, err)
	}

	// Verify swarm directory stays strictly flat with zero subdirectories.
	entries, err := os.ReadDir(startRes.Swarm.SwarmDir)
	if err != nil {
		t.Fatalf("ReadDir swarm dir: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			t.Fatalf("swarm dir must remain strictly flat, found subdir %q", entry.Name())
		}
	}

	// Verify Start fails (without launching lead) when writing ephemeral MCP config fails.
	notADir := filepath.Join(t.TempDir(), "tmpfile")
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	failHC := newMockHC(putDir)
	orchFail := New(Options{
		StateRoot:  stateRoot,
		HC:         failHC,
		Registry:   adapter.NewRegistry(nil),
		SelfBinary: "/usr/local/bin/caliper",
		WaitPoll:   10 * time.Millisecond,
	})
	t.Setenv("TMPDIR", notADir)
	t.Setenv("TMP", notADir)
	t.Setenv("TEMP", notADir)
	if _, err := orchFail.Start(ctx, StartArgs{
		Lead:  "claude",
		Cwd:   repo,
		Title: "Should Fail",
		NoUI:  true,
	}); err == nil {
		t.Fatal("expected Start to fail when ephemeral MCP config cannot be written")
	}
	if len(failHC.runs) != 1 {
		t.Fatalf("expected only supervisor run before aborting Start, got %d runs", len(failHC.runs))
	}
	if len(failHC.kills) != 1 {
		t.Fatalf("expected supervisor terminal to be killed on Start rollback, got %v", failHC.kills)
	}
}

func TestAddMarksLaunchBriefDeliveredOnlyForNewMember(t *testing.T) {
	ctx := context.Background()
	repo := initGitRepo(t)
	stateRoot := filepath.Join(t.TempDir(), "swarms")
	fakeHC := newMockHC(t.TempDir())
	orch := New(Options{
		StateRoot: stateRoot,
		HC:        fakeHC,
		Registry:  adapter.NewRegistry(nil),
	})

	initRes, err := orch.Init(ctx, InitArgs{
		Title:        "Brief Delivery Test",
		RepoDir:      repo,
		NoSupervisor: true,
	})
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	lead := mcp.CallerContext{SwarmID: initRes.SwarmID, Member: "coordinator", Role: mcp.RoleLead}

	if _, err := orch.Add(ctx, lead, mcp.AddArgs{
		Name:   "peer",
		Role:   "researcher",
		Engine: "codex",
		Brief:  "Stand by",
	}); err != nil {
		t.Fatalf("Add peer failed: %v", err)
	}

	addAny, err := orch.Add(ctx, lead, mcp.AddArgs{
		Name:   "impl",
		Role:   "engineer",
		Engine: "codex",
		Brief:  "Coordinate with @peer on the fix.",
	})
	if err != nil {
		t.Fatalf("Add impl failed: %v", err)
	}
	addRes := addAny.(AddResult)

	store, err := board.OpenDir(initRes.SwarmDir)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := store.GetPendingDeliveries()
	if err != nil {
		t.Fatal(err)
	}
	foundPeer := false
	for _, item := range pending {
		if item.Seq == addRes.Post.Seq && item.Target == "impl" {
			t.Fatalf("launch KindBrief delivery for new member impl must not stay pending: %+v", item)
		}
		if item.Seq == addRes.Post.Seq && item.Target == "peer" {
			foundPeer = true
		}
	}
	if !foundPeer {
		t.Fatalf("expected other mentioned member peer to remain pending for post #%d, got %+v", addRes.Post.Seq, pending)
	}

	events, err := store.ReadEvents(0)
	if err != nil {
		t.Fatal(err)
	}
	foundDelivered := false
	for _, ev := range events {
		if ev.Type == board.EventDeliveryOK && ev.Member == "impl" {
			if seq, ok := ev.Data["seq"].(float64); ok && int(seq) == addRes.Post.Seq && ev.Data["status"] == board.DeliveryDelivered {
				foundDelivered = true
			}
		}
	}
	if !foundDelivered {
		t.Fatalf("expected delivery_ok event for launch brief seq=%d target=impl", addRes.Post.Seq)
	}
}

func TestAgyReviewerStagesLocalDiffWhenPutTargetEmpty(t *testing.T) {
	ctx := context.Background()
	repo := initGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "app.txt"), []byte("v2-review\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stateRoot := filepath.Join(t.TempDir(), "swarms")
	fakeHC := newMockHC(t.TempDir())
	newOrch := func() *Orchestrator {
		return New(Options{
			StateRoot: stateRoot,
			HC:        fakeHC,
			Registry:  adapter.NewRegistry(nil),
		})
	}

	orch := newOrch()
	initRes, err := orch.Init(ctx, InitArgs{
		Title:        "No-Terminal Review",
		RepoDir:      repo,
		NoSupervisor: true,
	})
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	lead := mcp.CallerContext{SwarmID: initRes.SwarmID, Member: "coordinator", Role: mcp.RoleLead}

	addRev := func(name string) AddResult {
		t.Helper()
		resAny, err := orch.Add(ctx, lead, mcp.AddArgs{
			Name:      name,
			Role:      "reviewer",
			Engine:    "agy",
			Workspace: "inherit",
			Brief:     "Review uncommitted changes",
		})
		if err != nil {
			t.Fatalf("Add %s failed: %v", name, err)
		}
		res := resAny.(AddResult)
		wantPath := filepath.Join(os.TempDir(), fmt.Sprintf("caliper-review-%s-%s.diff", initRes.SwarmID, name))
		if res.DiffPath != wantPath {
			t.Fatalf("expected local diff path %q, got %q", wantPath, res.DiffPath)
		}
		t.Cleanup(func() { _ = os.Remove(res.DiffPath) })
		if !strings.Contains(res.Post.Body, res.DiffPath) {
			t.Fatalf("expected diff path %q in brief body", res.DiffPath)
		}
		info, err := os.Stat(res.DiffPath)
		if err != nil {
			t.Fatalf("expected staged diff file %s to exist: %v", res.DiffPath, err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("expected staged diff mode 0600, got %o", info.Mode().Perm())
		}
		data, err := os.ReadFile(res.DiffPath)
		if err != nil {
			t.Fatalf("read staged diff: %v", err)
		}
		if !strings.Contains(string(data), "v2-review") {
			t.Fatalf("expected diff content to include v2-review, got %q", string(data))
		}
		return res
	}

	rev1 := addRev("rev")
	rev2 := addRev("rev2")
	rev3 := addRev("rev3")
	if len(fakeHC.puts) != 0 {
		t.Fatalf("expected no TerminalPut calls when putTarget is empty, got %+v", fakeHC.puts)
	}

	// Verify fresh Orchestrator instances remove staged local diffs on Switch, Kill, and Close.
	if _, err := newOrch().Switch(ctx, lead, mcp.SwitchArgs{Name: "rev3", Engine: "codex", Reason: "switch"}); err != nil {
		t.Fatalf("Switch rev3 failed: %v", err)
	}
	if _, err := os.Stat(rev3.DiffPath); !os.IsNotExist(err) {
		t.Fatalf("expected Switch to remove staged diff %s, err=%v", rev3.DiffPath, err)
	}
	if _, err := newOrch().Kill(ctx, lead, mcp.KillArgs{Name: "rev"}); err != nil {
		t.Fatalf("Kill rev failed: %v", err)
	}
	if _, err := os.Stat(rev1.DiffPath); !os.IsNotExist(err) {
		t.Fatalf("expected Kill to remove staged diff %s, err=%v", rev1.DiffPath, err)
	}
	if _, err := newOrch().Close(ctx, CloseArgs{SwarmID: initRes.SwarmID, Reason: "done"}); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if _, err := os.Stat(rev2.DiffPath); !os.IsNotExist(err) {
		t.Fatalf("expected Close to remove staged diff %s, err=%v", rev2.DiffPath, err)
	}
}
