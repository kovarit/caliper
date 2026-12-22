// Package orchestrator implements Caliper v3 swarm control-plane operations
// for both the MCP server (mcp.Service) and the CLI.
package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kovarit/caliper"
	"github.com/kovarit/caliper/internal/adapter"
	"github.com/kovarit/caliper/internal/board"
	"github.com/kovarit/caliper/internal/hc"
	"github.com/kovarit/caliper/internal/mcp"
	"github.com/kovarit/caliper/internal/worktree"
)

const (
	labelSwarm      = "caliper.swarm"
	labelMember     = "caliper.member"
	labelRole       = "caliper.role"
	labelEngine     = "caliper.engine"
	labelSupervisor = "caliper.supervisor"

	statusSourceOSC7501     = "osc7501"
	statusSourceMCPFallback = "mcp_fallback"

	defaultWaitTimeoutSec = 60
	maxWaitTimeoutSec     = 3600
	defaultWaitPoll       = 200 * time.Millisecond
)

var validWorkerRoles = map[string]bool{
	"researcher": true,
	"architect":  true,
	"engineer":   true,
	"reviewer":   true,
	"verifier":   true,
}

// Options configures an Orchestrator instance.
type Options struct {
	StateRoot    string
	HC           hc.Client
	Registry     *adapter.Registry
	SelfBinary   string
	WorktreeBase string
	HCSession    string
	ExecApp      func(ctx context.Context, argv []string) error
	Now          func() time.Time
	WaitPoll     time.Duration
	Warn         io.Writer
}

// Orchestrator implements mcp.Service and CLI swarm lifecycle operations.
type Orchestrator struct {
	stateRoot    string
	hc           hc.Client
	registry     *adapter.Registry
	selfBinary   string
	worktreeBase string
	hcSession    string
	execApp      func(ctx context.Context, argv []string) error
	now          func() time.Time
	waitPoll     time.Duration
	warn         io.Writer

	mu         sync.Mutex
	mcpConfigs map[string]string
}

var _ mcp.Service = (*Orchestrator)(nil)

// New constructs an Orchestrator with defaults for unset optional fields.
func New(opts Options) *Orchestrator {
	reg := opts.Registry
	if reg == nil {
		reg = adapter.NewRegistry(nil)
	}
	selfBin := strings.TrimSpace(opts.SelfBinary)
	if selfBin == "" {
		if exe, err := os.Executable(); err == nil && exe != "" {
			selfBin = exe
		} else {
			selfBin = "caliper"
		}
	}
	sess := strings.TrimSpace(opts.HCSession)
	if sess == "" {
		sess = "default"
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	waitPoll := opts.WaitPoll
	if waitPoll <= 0 {
		waitPoll = defaultWaitPoll
	}
	warnOut := opts.Warn
	if warnOut == nil {
		warnOut = io.Discard
	}
	return &Orchestrator{
		stateRoot:    strings.TrimSpace(opts.StateRoot),
		hc:           opts.HC,
		registry:     reg,
		selfBinary:   selfBin,
		worktreeBase: strings.TrimSpace(opts.WorktreeBase),
		hcSession:    sess,
		execApp:      opts.ExecApp,
		now:          nowFn,
		waitPoll:     waitPoll,
		warn:         warnOut,
		mcpConfigs:   make(map[string]string),
	}
}

func (o *Orchestrator) resolveStateRoot() (string, error) {
	if o.stateRoot != "" {
		return o.stateRoot, nil
	}
	return board.DefaultStateRoot()
}

// InitArgs configures Init.
type InitArgs struct {
	Title        string
	SwarmID      string
	RepoDir      string
	Coordinator  string
	LeadEngine   string
	LeadModel    string
	LeadTerminal string
	MaxWorkers   int
	NoSupervisor bool
}

// InitResult reports the initialized swarm metadata.
type InitResult struct {
	SwarmID            string `json:"swarm_id"`
	SwarmDir           string `json:"swarm_dir"`
	RepoRoot           string `json:"repo_root"`
	BaseHead           string `json:"base_head"`
	Coordinator        string `json:"coordinator"`
	SupervisorTerminal string `json:"supervisor_terminal,omitempty"`
}

// Init validates the Git repository, creates a flat swarm store, registers the
// coordinator member, and spawns the per-swarm micro-supervisor unless skipped.
func (o *Orchestrator) Init(ctx context.Context, args InitArgs) (*InitResult, error) {
	title := strings.TrimSpace(args.Title)
	if title == "" {
		return nil, errors.New("swarm title is required")
	}
	repoDir := strings.TrimSpace(args.RepoDir)
	if repoDir == "" {
		repoDir = "."
	}
	repoRoot, err := worktree.RepoRoot(repoDir)
	if err != nil {
		return nil, fmt.Errorf("resolve git repo root: %w", err)
	}
	baseHead, err := worktree.HeadSHA(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve git HEAD SHA: %w", err)
	}
	stateRoot, err := o.resolveStateRoot()
	if err != nil {
		return nil, err
	}
	coordName := strings.TrimSpace(args.Coordinator)
	if coordName == "" {
		coordName = "coordinator"
	}
	if !args.NoSupervisor && o.hc == nil {
		return nil, errors.New("hc client is required to spawn supervisor (pass NoSupervisor to skip)")
	}

	meta := board.Meta{
		SwarmID:           strings.TrimSpace(args.SwarmID),
		Title:             title,
		RepoRoot:          repoRoot,
		BaseHead:          baseHead,
		HCSession:         o.hcSession,
		CoordinatorMember: coordName,
		MaxWorkers:        args.MaxWorkers,
	}
	lead := board.Member{
		Name:           coordName,
		Role:           mcp.RoleLead,
		Engine:         strings.TrimSpace(args.LeadEngine),
		Model:          strings.TrimSpace(args.LeadModel),
		PermissionMode: string(adapter.ModeEdit),
		Terminal:       strings.TrimSpace(args.LeadTerminal),
		WorkspaceMode:  "inherit",
		State:          board.StateWorking,
	}

	store, err := board.InitSwarm(stateRoot, meta, lead)
	if err != nil {
		return nil, err
	}

	res := &InitResult{
		SwarmID:     store.SwarmID(),
		SwarmDir:    store.Dir(),
		RepoRoot:    repoRoot,
		BaseHead:    baseHead,
		Coordinator: coordName,
	}

	if !args.NoSupervisor {
		supEnv := map[string]string{
			mcp.EnvSwarmID: store.SwarmID(),
		}
		if stateRoot != "" {
			supEnv["CALIPER_STATE_DIR"] = stateRoot
		}
		runRes, err := o.hc.TerminalRun(ctx, hc.RunParams{
			Argv: []string{o.selfBinary, "supervise", "--swarm", store.SwarmID()},
			Cwd:  repoRoot,
			Env:  supEnv,
			Name: "sup-" + store.SwarmID(),
			Labels: map[string]string{
				labelSwarm:      store.SwarmID(),
				labelSupervisor: "1",
			},
			OutliveParent: true,
			NoNotify:      true,
		})
		if err != nil {
			_ = store.CloseSwarm("supervisor launch failed")
			return nil, fmt.Errorf("spawn supervisor: %w", err)
		}
		if err := store.SetSupervisorTerminal(runRes.Address); err != nil {
			_ = o.hc.TerminalKill(ctx, hc.KillParams{Terminal: runRes.Address})
			_ = o.hc.TerminalRm(ctx, hc.RmParams{Terminal: runRes.Address, Force: true})
			_ = store.CloseSwarm("record supervisor terminal failed")
			return nil, fmt.Errorf("record supervisor terminal: %w", err)
		}
		res.SupervisorTerminal = runRes.Address
	}

	return res, nil
}

// StatusResult matches the JSON payload consumed by herdr-mod/caliper-swarm/main.js.
type StatusResult struct {
	SwarmDir string             `json:"swarm_dir,omitempty"`
	Swarms   []board.IndexEntry `json:"swarms"`
	Snapshot *board.Snapshot    `json:"snapshot,omitempty"`
}

// Status returns the swarm snapshot and index entries for MCP callers.
func (o *Orchestrator) Status(_ context.Context, caller mcp.CallerContext, args mcp.StatusArgs) (any, error) {
	swarmID := strings.TrimSpace(args.SwarmID)
	if swarmID == "" {
		swarmID = strings.TrimSpace(caller.SwarmID)
	}
	return o.StatusFor(swarmID, "")
}

// StatusFor returns the swarm status resolved by explicit swarmID or repo cwd.
// When no swarm exists for cwd, it returns an empty Swarms list without error.
func (o *Orchestrator) StatusFor(swarmID, cwd string) (StatusResult, error) {
	stateRoot, err := o.resolveStateRoot()
	if err != nil {
		return StatusResult{}, err
	}
	allSwarms, err := board.ListSwarms(stateRoot)
	if err != nil {
		return StatusResult{}, err
	}

	swarmID = strings.TrimSpace(swarmID)
	if swarmID != "" {
		store, err := board.OpenSwarm(stateRoot, swarmID)
		if err != nil {
			return StatusResult{}, err
		}
		snap, err := store.GetSnapshot()
		if err != nil {
			return StatusResult{}, err
		}
		matched := filterSwarmsByRepo(allSwarms, snap.Meta.RepoRoot)
		if len(matched) == 0 {
			matched = []board.IndexEntry{{
				SwarmID:   snap.Meta.SwarmID,
				Title:     snap.Meta.Title,
				RepoRoot:  snap.Meta.RepoRoot,
				HCSession: snap.Meta.HCSession,
				Status:    snap.Meta.Status,
				Dir:       store.Dir(),
				CreatedAt: snap.Meta.CreatedAt,
				UpdatedAt: snap.UpdatedAt,
			}}
		}
		return StatusResult{
			SwarmDir: store.Dir(),
			Swarms:   matched,
			Snapshot: &snap,
		}, nil
	}

	searchDir := strings.TrimSpace(cwd)
	if searchDir == "" {
		if wd, wdErr := os.Getwd(); wdErr == nil {
			searchDir = wd
		}
	}
	repoKey := searchDir
	if searchDir != "" {
		if root, rootErr := worktree.RepoRoot(searchDir); rootErr == nil {
			repoKey = root
		}
	}

	matched := allSwarms
	if repoKey != "" {
		matched = filterSwarmsByRepo(allSwarms, repoKey)
	}
	if matched == nil {
		matched = []board.IndexEntry{}
	}

	var store *board.Store
	if repoKey != "" {
		if active, findErr := board.FindActiveForRepo(stateRoot, repoKey); findErr == nil {
			store = active
		}
	}
	if store == nil && len(matched) > 0 {
		for _, entry := range matched {
			if entry.Status == board.StatusActive {
				if s, openErr := openEntry(stateRoot, entry); openErr == nil {
					store = s
					break
				}
			}
		}
		if store == nil {
			if s, openErr := openEntry(stateRoot, matched[0]); openErr == nil {
				store = s
			}
		}
	}

	if store == nil {
		return StatusResult{Swarms: matched}, nil
	}
	snap, err := store.GetSnapshot()
	if err != nil {
		return StatusResult{}, err
	}
	return StatusResult{
		SwarmDir: store.Dir(),
		Swarms:   matched,
		Snapshot: &snap,
	}, nil
}

// ReadResult is returned by Read.
type ReadResult struct {
	SwarmID     string       `json:"swarm_id"`
	Posts       []board.Post `json:"posts"`
	LastReadSeq int          `json:"last_read_seq"`
}

// Read fetches board posts, advances the caller's read cursor, and records the
// mcp_fallback status hint for non-OSC-7501 adapters.
func (o *Orchestrator) Read(_ context.Context, caller mcp.CallerContext, args mcp.ReadArgs) (any, error) {
	store, err := o.openCallerSwarm(caller.SwarmID, "")
	if err != nil {
		return nil, err
	}
	posts, err := store.ReadPosts(args.Since, args.Seqs, args.Limit)
	if err != nil {
		return nil, err
	}
	maxSeq := args.Since
	for _, p := range posts {
		if p.Seq > maxSeq {
			maxSeq = p.Seq
		}
	}
	if caller.Member != "" {
		if maxSeq > 0 {
			if err := store.MarkRead(caller.Member, maxSeq); err != nil && !errors.Is(err, board.ErrMemberNotFound) {
				return nil, err
			}
		}
		o.recordMCPFallbackHint(store, caller.Member)
	}
	return ReadResult{
		SwarmID:     store.SwarmID(),
		Posts:       posts,
		LastReadSeq: maxSeq,
	}, nil
}

// WaitResult is returned by Wait.
type WaitResult struct {
	SwarmID  string       `json:"swarm_id"`
	Status   string       `json:"status"` // "matched" | "waiting" | "closed"
	TimedOut bool         `json:"timed_out,omitempty"`
	Since    int          `json:"since"`
	LastSeq  int          `json:"last_seq,omitempty"`
	Posts    []board.Post `json:"posts"`
}

// Wait blocks until matching posts arrive after args.Since, the swarm closes,
// the context cancels, or timeout expires. Timeout returns status="waiting" without error.
func (o *Orchestrator) Wait(ctx context.Context, caller mcp.CallerContext, args mcp.WaitArgs) (any, error) {
	store, err := o.openCallerSwarm(caller.SwarmID, "")
	if err != nil {
		return nil, err
	}
	mentionsOnly := true
	if args.MentionsOnly != nil {
		mentionsOnly = *args.MentionsOnly
	}
	timeoutSec := args.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = defaultWaitTimeoutSec
	}
	if timeoutSec > maxWaitTimeoutSec {
		timeoutSec = maxWaitTimeoutSec
	}
	deadline := o.now().Add(time.Duration(timeoutSec) * time.Second)

	ticker := time.NewTicker(o.waitPoll)
	defer ticker.Stop()

	for {
		posts, err := store.ReadPosts(args.Since, nil, 0)
		if err != nil {
			return nil, err
		}
		matched := filterWaitPosts(posts, caller.Member, mentionsOnly)
		if len(matched) > 0 {
			lastSeq := args.Since
			for _, p := range matched {
				if p.Seq > lastSeq {
					lastSeq = p.Seq
				}
			}
			return WaitResult{
				SwarmID: store.SwarmID(),
				Status:  "matched",
				Since:   args.Since,
				LastSeq: lastSeq,
				Posts:   matched,
			}, nil
		}

		meta, err := store.GetMeta()
		if err != nil {
			return nil, err
		}
		if meta.Status == board.StatusClosed {
			return WaitResult{
				SwarmID: store.SwarmID(),
				Status:  "closed",
				Since:   args.Since,
				Posts:   []board.Post{},
			}, nil
		}

		if !o.now().Before(deadline) {
			return WaitResult{
				SwarmID:  store.SwarmID(),
				Status:   "waiting",
				TimedOut: true,
				Since:    args.Since,
				Posts:    []board.Post{},
			}, nil
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func filterWaitPosts(posts []board.Post, member string, mentionsOnly bool) []board.Post {
	var matched []board.Post
	for _, p := range posts {
		if member != "" && p.From == member {
			continue
		}
		if !mentionsOnly || member == "" {
			matched = append(matched, p)
			continue
		}
		for _, m := range p.Mentions {
			if m == member || m == "all" {
				matched = append(matched, p)
				break
			}
		}
	}
	return matched
}

// Post appends a board message for caller.Member and updates mcp_fallback status
// when the caller runs on a non-OSC-7501 adapter.
func (o *Orchestrator) Post(_ context.Context, caller mcp.CallerContext, args mcp.PostArgs) (any, error) {
	store, err := o.openCallerSwarm(caller.SwarmID, "")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(caller.Member) == "" {
		return nil, errors.New("caller member is required to post")
	}

	var evidence []board.Evidence
	if len(args.Evidence) > 0 {
		evidence = make([]board.Evidence, len(args.Evidence))
		for i, e := range args.Evidence {
			evidence[i] = board.Evidence{
				Cmd:      e.Cmd,
				Target:   e.Target,
				ExitCode: e.ExitCode,
				Summary:  e.Summary,
				TS:       e.TS,
			}
		}
	}

	saved, err := store.AppendPost(board.Post{
		From:     caller.Member,
		Mentions: args.Mentions,
		Kind:     args.Kind,
		Body:     args.Body,
		Refs:     args.Refs,
		Evidence: evidence,
	})
	if err != nil {
		return nil, err
	}
	o.recordMCPFallbackHint(store, caller.Member)
	return saved, nil
}

// AddResult reports the spawned worker member and brief post.
type AddResult struct {
	Member            board.Member `json:"member"`
	Post              board.Post   `json:"post"`
	DiffPath          string       `json:"diff_path,omitempty"`
	MainCheckoutDirty bool         `json:"main_checkout_dirty,omitempty"`
	MCPConfigPath     string       `json:"mcp_config_path,omitempty"`
}

// Add validates role/limits, optionally isolates a detached worktree, bundles a
// review diff for no-shell readonly reviewers, spawns the worker via direct argv,
// registers the member in roster.json, and posts the brief to board.jsonl.
func (o *Orchestrator) Add(ctx context.Context, caller mcp.CallerContext, args mcp.AddArgs) (any, error) {
	if caller.Role != mcp.RoleLead {
		return nil, errors.New("permission denied: swarm_add requires coordinator role 'lead'")
	}
	if o.hc == nil {
		return nil, errors.New("hc client is required to add a worker")
	}
	store, err := o.openCallerSwarm(caller.SwarmID, "")
	if err != nil {
		return nil, err
	}

	name := strings.TrimSpace(args.Name)
	if !board.IsValidMemberName(name) {
		return nil, fmt.Errorf("invalid member name %q", args.Name)
	}
	role := strings.ToLower(strings.TrimSpace(args.Role))
	if !validWorkerRoles[role] {
		return nil, fmt.Errorf("invalid role %q (expected researcher, architect, engineer, reviewer, or verifier)", args.Role)
	}
	if strings.TrimSpace(args.Brief) == "" {
		return nil, errors.New("worker brief is required")
	}
	adp, ok := o.registry.Get(args.Engine)
	if !ok {
		return nil, fmt.Errorf("unknown adapter engine %q", args.Engine)
	}
	workspace := strings.ToLower(strings.TrimSpace(args.Workspace))
	if workspace == "" {
		workspace = "inherit"
	}
	if workspace != "inherit" && workspace != "worktree" {
		return nil, fmt.Errorf("invalid workspace mode %q (expected inherit or worktree)", args.Workspace)
	}

	meta, err := store.GetMeta()
	if err != nil {
		return nil, err
	}
	if meta.Status == board.StatusClosed {
		return nil, board.ErrSwarmClosed
	}
	roster, err := store.GetRoster()
	if err != nil {
		return nil, err
	}
	if _, exists := roster.Members[name]; exists {
		return nil, fmt.Errorf("%w: %s", board.ErrDuplicateMember, name)
	}
	if err := checkMaxWorkers(meta, roster); err != nil {
		return nil, err
	}

	roleContract, err := caliper.RoleBody(role)
	if err != nil {
		return nil, err
	}

	mode := roleMode(role)
	cwd := meta.RepoRoot
	var wtPath string
	var wtDirty bool
	cleanupWT := false
	defer func() {
		if cleanupWT && wtPath != "" {
			_ = worktree.Remove(meta.RepoRoot, wtPath, true)
		}
	}()

	if workspace == "worktree" {
		wtBase := o.worktreeBaseDir(meta.SwarmID)
		wtRes, err := worktree.Create(meta.RepoRoot, wtBase, name, "HEAD")
		if err != nil {
			return nil, fmt.Errorf("create worktree for %s: %w", name, err)
		}
		wtPath = wtRes.Path
		wtDirty = wtRes.MainCheckoutDirty
		cwd = wtPath
		cleanupWT = true
	}

	brief := composeWorkerBrief(meta, name, role, workspace, wtPath, wtDirty, roleContract, args.Brief)

	putTarget := preferredPutTerminal(meta, roster, caller.Member)
	var diffPath string
	var localDiffPath string
	cleanupDiff := false
	defer func() {
		if cleanupDiff && localDiffPath != "" {
			_ = os.Remove(localDiffPath)
		}
	}()
	if role == "reviewer" && adp.Capabilities().NoShellInReadonly {
		bundle, err := worktree.BuildReviewDiff(cwd, 0)
		if err != nil {
			return nil, fmt.Errorf("build review diff: %w", err)
		}
		if putTarget == "" {
			stagedPath, err := writeReviewDiffFile(meta.SwarmID, name, bundle.Content)
			if err != nil {
				return nil, fmt.Errorf("stage review diff: %w", err)
			}
			diffPath = stagedPath
			localDiffPath = stagedPath
			cleanupDiff = true
		} else {
			putRes, err := o.hc.TerminalPut(ctx, putTarget, name+"-review.diff", bundle.Content)
			if err != nil {
				return nil, fmt.Errorf("upload review diff: %w", err)
			}
			diffPath = putRes.Path
		}
		brief += fmt.Sprintf(
			"\n\n## Review Diff Bundle\n- Path: %s\n- Tracked files: %d\n- Untracked files: %d\n",
			diffPath, len(bundle.TrackedFiles), len(bundle.UntrackedFiles),
		)
		if bundle.Truncated {
			brief += "- Note: bundle was truncated due to size limit; state coverage gaps explicitly.\n"
		}
	}

	var mcpConfigPath string
	cleanupMCP := false
	defer func() {
		if cleanupMCP && mcpConfigPath != "" {
			_ = os.Remove(mcpConfigPath)
		}
	}()
	if adp.Capabilities().EphemeralMCPFlag {
		cfgPath, err := o.writeEphemeralMCPConfig(meta.SwarmID, name)
		if err != nil {
			return nil, err
		}
		mcpConfigPath = cfgPath
		cleanupMCP = true
	}

	env := o.memberEnv(meta.SwarmID, name, role)
	spec, err := o.buildLaunchSafe(ctx, adp, putTarget, name, adapter.LaunchRequest{
		Mode:          mode,
		Model:         strings.TrimSpace(args.Model),
		Cwd:           cwd,
		Brief:         brief,
		MCPConfigPath: mcpConfigPath,
		Env:           env,
	})
	if err != nil {
		return nil, err
	}

	labels := map[string]string{
		labelSwarm:  meta.SwarmID,
		labelMember: name,
		labelRole:   role,
		labelEngine: adp.ID(),
	}
	runRes, err := o.hc.TerminalRun(ctx, hc.RunParams{
		Argv:          spec.Argv,
		Cwd:           spec.Cwd,
		Env:           spec.Env,
		Name:          meta.SwarmID + "-" + name,
		Labels:        labels,
		OutliveParent: workspace == "worktree",
	})
	if err != nil {
		return nil, fmt.Errorf("spawn worker %s: %w", name, err)
	}

	member := board.Member{
		Name:           name,
		Role:           role,
		Engine:         adp.ID(),
		Model:          strings.TrimSpace(args.Model),
		PermissionMode: string(mode),
		Terminal:       runRes.Address,
		WorkspaceMode:  workspace,
		WorktreePath:   wtPath,
		State:          board.StateStarting,
	}
	if err := store.AddMember(member); err != nil {
		_ = o.hc.TerminalKill(ctx, hc.KillParams{Terminal: runRes.Address})
		_ = o.hc.TerminalRm(ctx, hc.RmParams{Terminal: runRes.Address, Force: true})
		return nil, err
	}

	cleanupWT = false
	cleanupMCP = false
	cleanupDiff = false
	if mcpConfigPath != "" {
		o.trackMCPConfig(meta.SwarmID, name, mcpConfigPath)
	}

	from := strings.TrimSpace(caller.Member)
	if from == "" {
		from = meta.CoordinatorMember
	}
	post, err := store.AppendPost(board.Post{
		From:     from,
		Mentions: []string{name},
		Kind:     board.KindBrief,
		Body:     brief,
	})
	if err != nil {
		return nil, err
	}
	// Mark the launch brief delivery for the newly spawned member as delivered
	// since argv already passed it; leave any other mentioned members pending.
	if err := store.UpdateDelivery(post.Seq, name, func(d *board.DeliveryItem) {
		d.Status = board.DeliveryDelivered
		d.Terminal = runRes.Address
		d.NextRetryAt = ""
		d.LastError = ""
	}); err != nil && !errors.Is(err, board.ErrNotFound) {
		return nil, err
	}

	return AddResult{
		Member:            member,
		Post:              post,
		DiffPath:          diffPath,
		MainCheckoutDirty: wtDirty,
		MCPConfigPath:     mcpConfigPath,
	}, nil
}

// Switch replaces a member's CLI engine or model while preserving its cursor,
// history, and worktree, and emits a member_switched event.
func (o *Orchestrator) Switch(ctx context.Context, caller mcp.CallerContext, args mcp.SwitchArgs) (any, error) {
	if caller.Role != mcp.RoleLead {
		return nil, errors.New("permission denied: swarm_switch requires coordinator role 'lead'")
	}
	if o.hc == nil {
		return nil, errors.New("hc client is required to switch a worker")
	}
	store, err := o.openCallerSwarm(caller.SwarmID, "")
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(args.Name)
	meta, err := store.GetMeta()
	if err != nil {
		return nil, err
	}
	if meta.Status == board.StatusClosed {
		return nil, board.ErrSwarmClosed
	}
	roster, err := store.GetRoster()
	if err != nil {
		return nil, err
	}
	member, ok := roster.Members[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", board.ErrMemberNotFound, name)
	}
	if member.State == board.StateKilled {
		return nil, fmt.Errorf("cannot switch killed member %q", name)
	}
	newAdp, ok := o.registry.Get(args.Engine)
	if !ok {
		return nil, fmt.Errorf("unknown adapter engine %q", args.Engine)
	}

	oldEngine := member.Engine
	oldModel := member.Model
	oldTerm := member.Terminal
	if oldTerm != "" {
		_ = o.hc.TerminalKill(ctx, hc.KillParams{Terminal: oldTerm})
		_ = o.hc.TerminalRm(ctx, hc.RmParams{Terminal: oldTerm, Force: false})
	}
	o.removeMemberTempArtifacts(meta.SwarmID, name)

	mode := adapter.Mode(member.PermissionMode)
	if !mode.Valid() {
		mode = roleMode(member.Role)
	}
	cwd := member.WorktreePath
	if cwd == "" {
		cwd = meta.RepoRoot
	}

	var mcpConfigPath string
	cleanupMCP := false
	defer func() {
		if cleanupMCP && mcpConfigPath != "" {
			_ = os.Remove(mcpConfigPath)
		}
	}()
	if newAdp.Capabilities().EphemeralMCPFlag {
		cfgPath, err := o.writeEphemeralMCPConfig(meta.SwarmID, name)
		if err != nil {
			return nil, err
		}
		mcpConfigPath = cfgPath
		cleanupMCP = true
	}

	reason := strings.TrimSpace(args.Reason)
	if reason == "" {
		reason = "engine switch"
	}
	resumeBrief := fmt.Sprintf(
		"[caliper swarm=%s member=%s role=%s] Resuming after engine switch (%s -> %s; reason: %s). Call swarm_read(since=%d) (or caliper swarm read --swarm %s --since %d) to continue.",
		meta.SwarmID, name, member.Role, oldEngine, newAdp.ID(), sanitizeSingleLine(reason),
		member.LastReadSeq, meta.SwarmID, member.LastReadSeq,
	)

	putTarget := preferredPutTerminal(meta, roster, caller.Member)
	env := o.memberEnv(meta.SwarmID, name, member.Role)
	spec, err := o.buildLaunchSafe(ctx, newAdp, putTarget, name, adapter.LaunchRequest{
		Mode:          mode,
		Model:         strings.TrimSpace(args.Model),
		Cwd:           cwd,
		Brief:         resumeBrief,
		MCPConfigPath: mcpConfigPath,
		Env:           env,
	})
	if err != nil {
		return nil, err
	}

	labels := map[string]string{
		labelSwarm:  meta.SwarmID,
		labelMember: name,
		labelRole:   member.Role,
		labelEngine: newAdp.ID(),
	}
	runRes, err := o.hc.TerminalRun(ctx, hc.RunParams{
		Argv:          spec.Argv,
		Cwd:           spec.Cwd,
		Env:           spec.Env,
		Name:          meta.SwarmID + "-" + name,
		Labels:        labels,
		OutliveParent: member.WorkspaceMode == "worktree",
	})
	if err != nil {
		return nil, fmt.Errorf("spawn replacement worker %s: %w", name, err)
	}

	var updated board.Member
	if err := store.UpdateMember(name, func(m *board.Member) {
		m.Engine = newAdp.ID()
		m.Model = strings.TrimSpace(args.Model)
		m.Terminal = runRes.Address
		m.State = board.StateStarting
		m.StatusSource = ""
		m.LastError = ""
		updated = *m
	}); err != nil {
		_ = o.hc.TerminalKill(ctx, hc.KillParams{Terminal: runRes.Address})
		_ = o.hc.TerminalRm(ctx, hc.RmParams{Terminal: runRes.Address, Force: true})
		return nil, err
	}

	cleanupMCP = false
	if mcpConfigPath != "" {
		o.trackMCPConfig(meta.SwarmID, name, mcpConfigPath)
	}

	_, err = store.AppendEvent(board.TimelineEvent{
		Type:   board.EventMemberSwitched,
		Member: name,
		Data: map[string]any{
			"from_engine":  oldEngine,
			"to_engine":    newAdp.ID(),
			"from_model":   oldModel,
			"to_model":     strings.TrimSpace(args.Model),
			"old_terminal": oldTerm,
			"new_terminal": runRes.Address,
			"reason":       reason,
			"last_read":    updated.LastReadSeq,
		},
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// Land validates and applies a worker's detached worktree changes onto the main checkout.
func (o *Orchestrator) Land(_ context.Context, caller mcp.CallerContext, args mcp.LandArgs) (any, error) {
	if caller.Role != mcp.RoleLead {
		return nil, errors.New("permission denied: swarm_land requires coordinator role 'lead'")
	}
	store, err := o.openCallerSwarm(caller.SwarmID, "")
	if err != nil {
		return nil, err
	}
	meta, err := store.GetMeta()
	if err != nil {
		return nil, err
	}
	roster, err := store.GetRoster()
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(args.Name)
	member, ok := roster.Members[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", board.ErrMemberNotFound, name)
	}
	if strings.TrimSpace(member.WorktreePath) == "" {
		return nil, fmt.Errorf("member %q does not have a worktree", name)
	}

	res, err := worktree.Land(meta.RepoRoot, member.WorktreePath, args.DryRun)
	if err != nil {
		return res, err
	}
	if !args.DryRun {
		if _, evErr := store.AppendEvent(board.TimelineEvent{
			Type:   board.EventWorktreeLanded,
			Member: name,
			Data: map[string]any{
				"worktree_path":    member.WorktreePath,
				"patch_bytes":      res.PatchBytes,
				"applied_tracked":  res.AppliedTracked,
				"copied_untracked": res.CopiedUntracked,
			},
		}); evErr != nil {
			return res, evErr
		}
	}
	return res, nil
}

// KillResult reports the outcome of Kill.
type KillResult struct {
	Name            string `json:"name"`
	State           string `json:"state"`
	WorktreeRemoved bool   `json:"worktree_removed"`
}

// Kill stops a worker terminal and removes its worktree, refusing dirty unlanded
// worktrees unless Force is true.
func (o *Orchestrator) Kill(ctx context.Context, caller mcp.CallerContext, args mcp.KillArgs) (any, error) {
	if caller.Role != mcp.RoleLead {
		return nil, errors.New("permission denied: swarm_kill requires coordinator role 'lead'")
	}
	store, err := o.openCallerSwarm(caller.SwarmID, "")
	if err != nil {
		return nil, err
	}
	meta, err := store.GetMeta()
	if err != nil {
		return nil, err
	}
	roster, err := store.GetRoster()
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(args.Name)
	member, ok := roster.Members[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", board.ErrMemberNotFound, name)
	}

	wtRemoved := false
	if strings.TrimSpace(member.WorktreePath) != "" {
		if err := worktree.Remove(meta.RepoRoot, member.WorktreePath, args.Force); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		} else {
			wtRemoved = true
		}
	}

	if member.Terminal != "" && o.hc != nil {
		_ = o.hc.TerminalKill(ctx, hc.KillParams{Terminal: member.Terminal})
		_ = o.hc.TerminalRm(ctx, hc.RmParams{Terminal: member.Terminal, Force: args.Force})
	}
	o.removeMemberTempArtifacts(meta.SwarmID, name)

	if err := store.RemoveMember(name); err != nil {
		return nil, err
	}
	return KillResult{
		Name:            name,
		State:           board.StateKilled,
		WorktreeRemoved: wtRemoved,
	}, nil
}

// CloseArgs configures Close.
type CloseArgs struct {
	SwarmID string
	Cwd     string
	Force   bool
	Reason  string
}

// CloseResult reports the outcome of Close.
type CloseResult struct {
	SwarmID          string   `json:"swarm_id"`
	Status           string   `json:"status"`
	StoppedTerminals []string `json:"stopped_terminals,omitempty"`
	RemovedWorktrees []string `json:"removed_worktrees,omitempty"`
}

// Close refuses to shut down a swarm with dirty unlanded worktrees unless Force
// is set, then cleans up worktrees and managed terminals and closes the board.
func (o *Orchestrator) Close(ctx context.Context, args CloseArgs) (CloseResult, error) {
	store, err := o.openCallerSwarm(args.SwarmID, args.Cwd)
	if err != nil {
		return CloseResult{}, err
	}
	meta, err := store.GetMeta()
	if err != nil {
		return CloseResult{}, err
	}
	roster, err := store.GetRoster()
	if err != nil {
		return CloseResult{}, err
	}

	var dirtyMembers []string
	if !args.Force {
		for name, m := range roster.Members {
			if strings.TrimSpace(m.WorktreePath) == "" {
				continue
			}
			if _, statErr := os.Stat(m.WorktreePath); statErr != nil {
				continue
			}
			st, inspErr := worktree.Inspect(m.WorktreePath)
			if inspErr != nil {
				return CloseResult{}, fmt.Errorf("inspect worktree for %s: %w", name, inspErr)
			}
			if !st.Clean {
				dirtyMembers = append(dirtyMembers, name)
			}
		}
		if len(dirtyMembers) > 0 {
			sort.Strings(dirtyMembers)
			return CloseResult{}, fmt.Errorf("refusing to close swarm with dirty unlanded worktrees [%s]; land or pass force=true", strings.Join(dirtyMembers, ", "))
		}
	}

	var removedWT []string
	for name, m := range roster.Members {
		if strings.TrimSpace(m.WorktreePath) == "" {
			continue
		}
		if _, statErr := os.Stat(m.WorktreePath); statErr != nil {
			continue
		}
		if err := worktree.Remove(meta.RepoRoot, m.WorktreePath, args.Force); err != nil {
			return CloseResult{}, fmt.Errorf("remove worktree for %s: %w", name, err)
		}
		removedWT = append(removedWT, name)
	}
	sort.Strings(removedWT)

	var stopped []string
	if o.hc != nil {
		names := make([]string, 0, len(roster.Members))
		for name := range roster.Members {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			m := roster.Members[name]
			if name == meta.CoordinatorMember || m.Role == mcp.RoleLead {
				continue
			}
			if m.State == board.StateKilled || strings.TrimSpace(m.Terminal) == "" {
				continue
			}
			_ = o.hc.TerminalKill(ctx, hc.KillParams{Terminal: m.Terminal})
			_ = o.hc.TerminalRm(ctx, hc.RmParams{Terminal: m.Terminal, Force: args.Force})
			stopped = append(stopped, m.Terminal)
		}
		if sup := strings.TrimSpace(meta.SupervisorTerminal); sup != "" {
			_ = o.hc.TerminalKill(ctx, hc.KillParams{Terminal: sup})
			_ = o.hc.TerminalRm(ctx, hc.RmParams{Terminal: sup, Force: args.Force})
			stopped = append(stopped, sup)
		}
	}
	o.cleanupSwarmTempArtifacts(meta.SwarmID, roster)

	reason := strings.TrimSpace(args.Reason)
	if reason == "" {
		reason = "closed by coordinator"
	}
	if err := store.CloseSwarm(reason); err != nil {
		return CloseResult{}, err
	}
	return CloseResult{
		SwarmID:          meta.SwarmID,
		Status:           board.StatusClosed,
		StoppedTerminals: stopped,
		RemovedWorktrees: removedWT,
	}, nil
}

// StartArgs configures Start.
type StartArgs struct {
	Lead       string
	Model      string
	Cwd        string
	Title      string
	NoUI       bool
	MaxWorkers int
}

// StartResult reports the launched lead terminal, swarm, and UI status.
type StartResult struct {
	Swarm        InitResult `json:"swarm"`
	LeadEngine   string     `json:"lead_engine"`
	LeadTerminal string     `json:"lead_terminal"`
	UI           UIResult   `json:"ui"`
}

// Start initializes a swarm, launches the interactive lead CLI in herdr-core,
// and opens the caliper-swarm Herdr App mod pane unless NoUI is set.
func (o *Orchestrator) Start(ctx context.Context, args StartArgs) (*StartResult, error) {
	if o.hc == nil {
		return nil, errors.New("hc client is required for caliper start")
	}
	cwd := strings.TrimSpace(args.Cwd)
	if cwd == "" {
		cwd = "."
	}
	leadID := strings.ToLower(strings.TrimSpace(args.Lead))
	if leadID == "" {
		for _, det := range o.registry.DetectAll(ctx) {
			if det.Installed && det.Wave == 1 {
				leadID = det.ID
				break
			}
		}
		if leadID == "" {
			for _, det := range o.registry.DetectAll(ctx) {
				if det.Installed {
					leadID = det.ID
					break
				}
			}
		}
	}
	if leadID == "" {
		return nil, errors.New("no installed CLI adapter found; install a supported CLI or pass --lead")
	}
	adp, ok := o.registry.Get(leadID)
	if !ok {
		return nil, fmt.Errorf("unknown lead engine %q", leadID)
	}
	title := strings.TrimSpace(args.Title)
	if title == "" {
		title = "Caliper Swarm"
	}

	initRes, err := o.Init(ctx, InitArgs{
		Title:       title,
		RepoDir:     cwd,
		Coordinator: "coordinator",
		LeadEngine:  adp.ID(),
		LeadModel:   strings.TrimSpace(args.Model),
		MaxWorkers:  args.MaxWorkers,
	})
	if err != nil {
		return nil, err
	}

	env := o.memberEnv(initRes.SwarmID, initRes.Coordinator, mcp.RoleLead)
	var mcpConfigPath string
	cleanupStart := true
	defer func() {
		if !cleanupStart {
			return
		}
		if mcpConfigPath != "" {
			o.removeMemberTempArtifacts(initRes.SwarmID, initRes.Coordinator)
		}
		if initRes.SupervisorTerminal != "" {
			_ = o.hc.TerminalKill(ctx, hc.KillParams{Terminal: initRes.SupervisorTerminal})
			_ = o.hc.TerminalRm(ctx, hc.RmParams{Terminal: initRes.SupervisorTerminal, Force: true})
		}
		if store, openErr := board.OpenDir(initRes.SwarmDir); openErr == nil {
			_ = store.CloseSwarm("lead launch failed")
		}
	}()
	if adp.Capabilities().EphemeralMCPFlag {
		cfgPath, cfgErr := o.writeEphemeralMCPConfig(initRes.SwarmID, initRes.Coordinator)
		if cfgErr != nil {
			return nil, fmt.Errorf("write ephemeral mcp config: %w", cfgErr)
		}
		mcpConfigPath = cfgPath
		o.trackMCPConfig(initRes.SwarmID, initRes.Coordinator, cfgPath)
	}
	spec, err := adp.BuildLaunch(adapter.LaunchRequest{
		Mode:          adapter.ModeEdit,
		Model:         strings.TrimSpace(args.Model),
		Cwd:           initRes.RepoRoot,
		MCPConfigPath: mcpConfigPath,
		Env:           env,
	})
	if err != nil {
		return nil, err
	}

	runRes, err := o.hc.TerminalRun(ctx, hc.RunParams{
		Argv: spec.Argv,
		Cwd:  spec.Cwd,
		Env:  spec.Env,
		Name: initRes.SwarmID + "-lead",
		Labels: map[string]string{
			labelSwarm:  initRes.SwarmID,
			labelMember: initRes.Coordinator,
			labelRole:   mcp.RoleLead,
			labelEngine: adp.ID(),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("launch lead %s: %w", adp.ID(), err)
	}
	cleanupStart = false

	if store, openErr := board.OpenDir(initRes.SwarmDir); openErr == nil {
		_ = store.UpdateMember(initRes.Coordinator, func(m *board.Member) {
			m.Terminal = runRes.Address
			m.State = board.StateWorking
		})
	}

	uiRes := UIResult{}
	if !args.NoUI {
		uiRes, _ = o.OpenUI(ctx, UIArgs{SwarmID: initRes.SwarmID, Cwd: initRes.RepoRoot})
		if uiRes.Warning != "" {
			_, _ = fmt.Fprintf(o.warn, "warning: %s\n", uiRes.Warning)
		}
	}

	return &StartResult{
		Swarm:        *initRes,
		LeadEngine:   adp.ID(),
		LeadTerminal: runRes.Address,
		UI:           uiRes,
	}, nil
}

// UIArgs configures OpenUI.
type UIArgs struct {
	SwarmID string
	Cwd     string
}

// UIResult describes the outcome of opening the Herdr App mod pane.
type UIResult struct {
	Opened   bool   `json:"opened"`
	SwarmDir string `json:"swarm_dir,omitempty"`
	Fallback string `json:"fallback,omitempty"`
	Warning  string `json:"warning,omitempty"`
}

// OpenUI opens the caliper-swarm Herdr App mod pane via `herdr-app do pane.split`,
// falling back to a compact status summary when herdr-app is unavailable.
func (o *Orchestrator) OpenUI(ctx context.Context, args UIArgs) (UIResult, error) {
	status, err := o.StatusFor(args.SwarmID, args.Cwd)
	if err != nil {
		return UIResult{}, err
	}
	res := UIResult{SwarmDir: status.SwarmDir}

	payloadObj := map[string]any{
		"direction": "right",
		"mod":       "caliper-swarm",
		"props": map[string]string{
			"swarmDir": status.SwarmDir,
		},
	}
	payloadBytes, err := json.Marshal(payloadObj)
	if err != nil {
		return UIResult{}, err
	}
	argv := []string{"herdr-app", "do", "pane.split", "--direction", "right", string(payloadBytes)}

	if o.execApp != nil {
		if err := o.execApp(ctx, argv); err != nil {
			res.Warning = fmt.Sprintf("herdr-app unavailable: %v", err)
			res.Fallback = formatCompactStatus(status)
			return res, nil
		}
		res.Opened = true
		return res, nil
	}

	bin, err := exec.LookPath("herdr-app")
	if err != nil {
		res.Warning = "herdr-app not found in PATH; showing status summary"
		res.Fallback = formatCompactStatus(status)
		return res, nil
	}
	cmd := exec.CommandContext(ctx, bin, argv[1:]...)
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		detail := strings.TrimSpace(string(out))
		if detail != "" {
			res.Warning = fmt.Sprintf("herdr-app failed: %v: %s", runErr, detail)
		} else {
			res.Warning = fmt.Sprintf("herdr-app failed: %v", runErr)
		}
		res.Fallback = formatCompactStatus(status)
		return res, nil
	}
	res.Opened = true
	return res, nil
}

func (o *Orchestrator) openCallerSwarm(swarmID, cwd string) (*board.Store, error) {
	stateRoot, err := o.resolveStateRoot()
	if err != nil {
		return nil, err
	}
	id := strings.TrimSpace(swarmID)
	if id != "" {
		return board.OpenSwarm(stateRoot, id)
	}
	dir := strings.TrimSpace(cwd)
	if dir == "" {
		dir, err = os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("resolve working dir: %w", err)
		}
	}
	repoKey := dir
	if root, rootErr := worktree.RepoRoot(dir); rootErr == nil {
		repoKey = root
	}
	return board.FindActiveForRepo(stateRoot, repoKey)
}

func (o *Orchestrator) recordMCPFallbackHint(store *board.Store, memberName string) {
	roster, err := store.GetRoster()
	if err != nil {
		return
	}
	m, ok := roster.Members[memberName]
	if !ok || m.State == board.StateKilled || m.StatusSource == statusSourceOSC7501 {
		return
	}
	adp, ok := o.registry.Get(m.Engine)
	if !ok || adp.Capabilities().NativeOSC7501 {
		return
	}
	_ = store.UpdateMember(memberName, func(cur *board.Member) {
		if cur.State == board.StateKilled || cur.StatusSource == statusSourceOSC7501 {
			return
		}
		cur.StatusSource = statusSourceMCPFallback
		if cur.State == "" || cur.State == board.StateStarting {
			cur.State = board.StateWaiting
		}
	})
}

func (o *Orchestrator) buildLaunchSafe(
	ctx context.Context,
	adp adapter.Adapter,
	putTarget, memberName string,
	req adapter.LaunchRequest,
) (adapter.LaunchSpec, error) {
	// Proactively avoid multiline inline briefs on Windows cmd shims.
	if adp.Capabilities().IsCmdShimOnWindows && runtime.GOOS == "windows" && strings.ContainsAny(req.Brief, "\r\n\x00") {
		shortPrompt, err := o.stageBriefAsFile(ctx, putTarget, memberName, req.Brief)
		if err != nil {
			return adapter.LaunchSpec{}, err
		}
		req.Brief = shortPrompt
	}
	spec, err := adp.BuildLaunch(req)
	if err != nil && adp.Capabilities().IsCmdShimOnWindows && strings.ContainsAny(req.Brief, "\r\n\x00") {
		shortPrompt, stageErr := o.stageBriefAsFile(ctx, putTarget, memberName, req.Brief)
		if stageErr != nil {
			return adapter.LaunchSpec{}, err
		}
		req.Brief = shortPrompt
		return adp.BuildLaunch(req)
	}
	return spec, err
}

func (o *Orchestrator) stageBriefAsFile(ctx context.Context, putTarget, memberName, brief string) (string, error) {
	var path string
	if o.hc != nil {
		if putRes, err := o.hc.TerminalPut(ctx, putTarget, memberName+"-brief.md", []byte(brief)); err == nil && putRes.Path != "" {
			path = putRes.Path
		}
	}
	if path == "" {
		tmp, err := os.CreateTemp("", "caliper-brief-"+memberName+"-*.md")
		if err != nil {
			return "", fmt.Errorf("create temp brief file: %w", err)
		}
		path = tmp.Name()
		if _, err := tmp.WriteString(brief); err != nil {
			_ = tmp.Close()
			_ = os.Remove(path)
			return "", err
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(path)
			return "", err
		}
	}
	return sanitizeSingleLine("Read your assignment brief at " + path + " and start immediately."), nil
}

func (o *Orchestrator) worktreeBaseDir(swarmID string) string {
	if o.worktreeBase != "" {
		return filepath.Join(o.worktreeBase, swarmID)
	}
	stateRoot, err := o.resolveStateRoot()
	if err != nil {
		return filepath.Join(os.TempDir(), "caliper-worktrees", swarmID)
	}
	return filepath.Join(filepath.Dir(stateRoot), "worktrees", swarmID)
}

func (o *Orchestrator) memberEnv(swarmID, member, role string) map[string]string {
	env := map[string]string{
		mcp.EnvSwarmID: swarmID,
		mcp.EnvMember:  member,
		mcp.EnvRole:    role,
	}
	if o.stateRoot != "" {
		env["CALIPER_STATE_DIR"] = o.stateRoot
	}
	return env
}

func ephemeralMCPConfigPath(swarmID, member string) (string, error) {
	if !board.IsValidSwarmID(swarmID) {
		return "", fmt.Errorf("invalid swarm id %q for ephemeral mcp config", swarmID)
	}
	if !board.IsValidMemberName(member) {
		return "", fmt.Errorf("invalid member name %q for ephemeral mcp config", member)
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("caliper-mcp-%s-%s.json", swarmID, member)), nil
}

func reviewDiffTempPath(swarmID, member string) (string, error) {
	if !board.IsValidSwarmID(swarmID) {
		return "", fmt.Errorf("invalid swarm id %q for review diff", swarmID)
	}
	if !board.IsValidMemberName(member) {
		return "", fmt.Errorf("invalid member name %q for review diff", member)
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("caliper-review-%s-%s.diff", swarmID, member)), nil
}

func writeTempFile0600(destPath string, data []byte) error {
	dir := filepath.Dir(destPath)
	base := filepath.Base(destPath)
	f, err := os.CreateTemp(dir, "."+base+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func writeReviewDiffFile(swarmID, member string, data []byte) (string, error) {
	path, err := reviewDiffTempPath(swarmID, member)
	if err != nil {
		return "", err
	}
	if err := writeTempFile0600(path, data); err != nil {
		return "", fmt.Errorf("create staged review diff: %w", err)
	}
	return path, nil
}

func (o *Orchestrator) writeEphemeralMCPConfig(swarmID, member string) (string, error) {
	path, err := ephemeralMCPConfigPath(swarmID, member)
	if err != nil {
		return "", err
	}
	payload := map[string]any{
		"mcpServers": map[string]any{
			"caliper": map[string]any{
				"type":    "stdio",
				"command": o.selfBinary,
				"args":    []string{"mcp"},
			},
		},
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	if err := writeTempFile0600(path, data); err != nil {
		return "", fmt.Errorf("create ephemeral mcp config: %w", err)
	}
	return path, nil
}

func (o *Orchestrator) trackMCPConfig(swarmID, member, path string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.mcpConfigs[swarmID+"/"+member] = path
}

func (o *Orchestrator) removeMemberTempArtifacts(swarmID, member string) {
	o.mu.Lock()
	key := swarmID + "/" + member
	tracked := o.mcpConfigs[key]
	delete(o.mcpConfigs, key)
	o.mu.Unlock()

	candidates := []string{tracked}
	if p, err := ephemeralMCPConfigPath(swarmID, member); err == nil {
		candidates = append(candidates, p)
	}
	if p, err := reviewDiffTempPath(swarmID, member); err == nil {
		candidates = append(candidates, p)
	}
	seen := make(map[string]bool, len(candidates))
	for _, p := range candidates {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		_ = os.Remove(p)
	}
}

func (o *Orchestrator) cleanupSwarmTempArtifacts(swarmID string, roster board.Roster) {
	prefix := swarmID + "/"
	var paths []string
	o.mu.Lock()
	for k, p := range o.mcpConfigs {
		if strings.HasPrefix(k, prefix) {
			paths = append(paths, p)
			delete(o.mcpConfigs, k)
		}
	}
	o.mu.Unlock()
	for name := range roster.Members {
		if p, err := ephemeralMCPConfigPath(swarmID, name); err == nil {
			paths = append(paths, p)
		}
		if p, err := reviewDiffTempPath(swarmID, name); err == nil {
			paths = append(paths, p)
		}
	}
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		_ = os.Remove(p)
	}
}

func checkMaxWorkers(meta board.Meta, roster board.Roster) error {
	if meta.MaxWorkers <= 0 {
		return nil
	}
	active := 0
	for name, m := range roster.Members {
		if m.State == board.StateKilled {
			continue
		}
		if name == meta.CoordinatorMember || m.Role == mcp.RoleLead {
			continue
		}
		active++
	}
	if active >= meta.MaxWorkers {
		return fmt.Errorf("%w (%d)", board.ErrMaxWorkers, meta.MaxWorkers)
	}
	return nil
}

func roleMode(role string) adapter.Mode {
	switch role {
	case "researcher", "architect", "reviewer":
		return adapter.ModeReadonly
	case "verifier":
		return adapter.ModeVerify
	default:
		return adapter.ModeEdit
	}
}

func composeWorkerBrief(meta board.Meta, name, role, workspace, wtPath string, wtDirty bool, roleContract, assignment string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[caliper swarm=%s member=%s role=%s workspace=%s]\n", meta.SwarmID, name, role, workspace)
	if wtPath != "" {
		fmt.Fprintf(&b, "Worktree: %s\n", wtPath)
		if wtDirty {
			b.WriteString("Warning: main checkout had uncommitted changes when this worktree was detached from HEAD.\n")
		}
	}
	b.WriteString("\n")
	b.WriteString(roleContract)
	b.WriteString("\n\n## Assignment\n")
	b.WriteString(strings.TrimSpace(assignment))
	b.WriteString("\n\nReport progress and completion using swarm_post (or `caliper swarm post --swarm ")
	b.WriteString(meta.SwarmID)
	b.WriteString("`).")
	return b.String()
}

func preferredPutTerminal(meta board.Meta, roster board.Roster, callerMember string) string {
	if callerMember != "" {
		if m, ok := roster.Members[callerMember]; ok && strings.TrimSpace(m.Terminal) != "" {
			return strings.TrimSpace(m.Terminal)
		}
	}
	if meta.CoordinatorMember != "" {
		if m, ok := roster.Members[meta.CoordinatorMember]; ok && strings.TrimSpace(m.Terminal) != "" {
			return strings.TrimSpace(m.Terminal)
		}
	}
	return strings.TrimSpace(meta.SupervisorTerminal)
}

func sanitizeSingleLine(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\x00", "")
	return strings.TrimSpace(s)
}

func filterSwarmsByRepo(entries []board.IndexEntry, repoRoot string) []board.IndexEntry {
	target := canonicalPath(repoRoot)
	out := []board.IndexEntry{}
	for _, entry := range entries {
		if samePath(canonicalPath(entry.RepoRoot), target) {
			out = append(out, entry)
		}
	}
	return out
}

func openEntry(stateRoot string, entry board.IndexEntry) (*board.Store, error) {
	if strings.TrimSpace(entry.Dir) != "" {
		return board.OpenDir(entry.Dir)
	}
	return board.OpenSwarm(stateRoot, entry.SwarmID)
}

func canonicalPath(p string) string {
	if strings.TrimSpace(p) == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func formatCompactStatus(status StatusResult) string {
	if status.Snapshot == nil {
		return "No active Caliper swarm."
	}
	snap := status.Snapshot
	var b strings.Builder
	fmt.Fprintf(&b, "Swarm: %s (%s) [%s]\n", snap.Meta.Title, snap.Meta.SwarmID, snap.Meta.Status)
	fmt.Fprintf(&b, "Members: %d | Posts: %d | Pending deliveries: %d\n", len(snap.Members), snap.PostCount, len(snap.DeliveryQueue))
	for _, m := range snap.Members {
		fmt.Fprintf(&b, "  - %s (%s, %s): %s\n", m.Name, m.Role, m.Engine, m.State)
	}
	return strings.TrimRight(b.String(), "\n")
}
