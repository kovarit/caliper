// Command caliper is the single-binary CLI, MCP server, and per-swarm
// supervisor for Caliper v3.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kovarit/caliper"
	"github.com/kovarit/caliper/internal/adapter"
	"github.com/kovarit/caliper/internal/board"
	"github.com/kovarit/caliper/internal/hc"
	"github.com/kovarit/caliper/internal/mcp"
	"github.com/kovarit/caliper/internal/orchestrator"
	"github.com/kovarit/caliper/internal/setup"
	"github.com/kovarit/caliper/internal/supervisor"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cmd := args[0]
	rest := args[1:]

	switch cmd {
	case "version", "--version", "-v":
		fmt.Fprintln(stdout, caliper.Version())
		return 0
	case "help", "--help", "-h":
		printUsage(stdout)
		return 0
	case "setup":
		return cmdSetup(ctx, rest, stdout, stderr)
	case "doctor":
		return cmdDoctor(ctx, rest, stdout, stderr)
	case "start":
		return cmdStart(ctx, rest, stdout, stderr)
	case "ui":
		return cmdUI(ctx, rest, stdout, stderr)
	case "swarm":
		return cmdSwarm(ctx, rest, stdout, stderr)
	case "mcp":
		return cmdMCP(ctx, rest, stdin, stdout, stderr)
	case "supervise":
		return cmdSupervise(ctx, rest, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command: %s\n", cmd)
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: caliper <command> [flags] [args]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  setup      Install or uninstall Caliper skills, MCP configs, and Herdr App mod")
	fmt.Fprintln(w, "  doctor     Run zero-token environment health checks")
	fmt.Fprintln(w, "  start      Launch a lead CLI, initialize a swarm, and open the UI mod")
	fmt.Fprintln(w, "  ui         Open the caliper-swarm Herdr App mod (or print summary)")
	fmt.Fprintln(w, "  swarm      Manage swarms (init, status, add, post, read, wait, switch, land, kill, close)")
	fmt.Fprintln(w, "  mcp        Run the built-in stdio MCP control-plane server")
	fmt.Fprintln(w, "  supervise  Run the per-swarm micro-supervisor (internal)")
	fmt.Fprintln(w, "  version    Print the Caliper version")
}

func cmdSetup(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("setup", stderr)
	yes := fs.Bool("yes", false, "non-interactive mode")
	reconfigure := fs.Bool("reconfigure", false, "reconfigure existing installation")
	uninstall := fs.Bool("uninstall", false, "remove only Caliper-managed entries and files")
	dryRun := fs.Bool("dry-run", false, "report planned actions without modifying files")
	binaryPath := fs.String("binary", "", "path to caliper binary for MCP configs")
	modDir := fs.String("mod-dir", "", "override Herdr App mod directory")
	configDir := fs.String("config-dir", "", "override caliper config directory")
	homeDir := fs.String("home", "", "override home directory")
	session := fs.String("session", "", "herdr-core session name")
	asJSON := fs.Bool("json", false, "output JSON")

	if _, err := parseReordered(fs, args); err != nil {
		return 2
	}

	res, err := setup.RunSetup(ctx, setup.SetupOptions{
		HomeDir:     *homeDir,
		ConfigDir:   *configDir,
		AppModDir:   *modDir,
		BinaryPath:  *binaryPath,
		Yes:         *yes,
		Reconfigure: *reconfigure,
		Uninstall:   *uninstall,
		DryRun:      *dryRun,
		HCSession:   *session,
		Out:         stderr,
	})
	if err != nil {
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return 1
	}

	if *asJSON {
		return writeJSON(stdout, stderr, res)
	}

	verb := "Installed"
	if res.Action == "uninstall" {
		verb = "Uninstalled"
	}
	if res.DryRun {
		verb += " (dry-run)"
	}
	fmt.Fprintf(stdout, "%s Caliper %s\n", verb, caliper.Version())
	if len(res.ConfiguredAdapters) > 0 {
		fmt.Fprintf(stdout, "Adapters: %s\n", strings.Join(res.ConfiguredAdapters, ", "))
	}
	if len(res.InstalledModFiles) > 0 {
		fmt.Fprintf(stdout, "Mod files written: %d (%s)\n", len(res.InstalledModFiles), res.AppModDir)
	}
	if len(res.RemovedModFiles) > 0 {
		fmt.Fprintf(stdout, "Mod files removed: %d (%s)\n", len(res.RemovedModFiles), res.AppModDir)
	}
	for _, p := range res.PreservedFiles {
		fmt.Fprintf(stdout, "Preserved: %s\n", p)
	}
	for _, n := range res.Notes {
		fmt.Fprintf(stdout, "Note: %s\n", n)
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "warning: %s\n", w)
	}
	return 0
}

func cmdDoctor(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("doctor", stderr)
	asJSON := fs.Bool("json", false, "output structured JSON report")
	session := fs.String("session", "", "herdr-core session name")
	modDir := fs.String("mod-dir", "", "override Herdr App mod directory")
	configDir := fs.String("config-dir", "", "override caliper config directory")
	homeDir := fs.String("home", "", "override home directory")

	if _, err := parseReordered(fs, args); err != nil {
		return 2
	}

	report := setup.RunDoctor(ctx, setup.SetupOptions{
		HomeDir:   *homeDir,
		ConfigDir: *configDir,
		AppModDir: *modDir,
		HCSession: *session,
	})

	if *asJSON {
		if code := writeJSON(stdout, stderr, report); code != 0 {
			return code
		}
	} else {
		fmt.Fprint(stdout, setup.FormatDoctorTable(report))
	}
	if !report.OK {
		return 1
	}
	return 0
}

func cmdStart(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("start", stderr)
	lead := fs.String("lead", "", "lead CLI engine id")
	noUI := fs.Bool("no-ui", false, "do not open Herdr App mod pane")
	model := fs.String("model", "", "model override for lead CLI")
	cwd := fs.String("cwd", "", "project directory")
	title := fs.String("title", "", "swarm title")
	session := fs.String("session", "", "herdr-core session name")
	maxWorkers := fs.Int("max-workers", 0, "maximum active workers")
	asJSON := fs.Bool("json", false, "output JSON")

	pos, err := parseReordered(fs, args)
	if err != nil {
		return 2
	}
	if *title == "" && len(pos) > 0 {
		*title = strings.Join(pos, " ")
	}

	client, err := dialHC(ctx, *session)
	if err != nil {
		fmt.Fprintf(stderr, "connect to herdr-core: %v\n", err)
		return 1
	}
	defer func() { _ = client.Close() }()

	orch := newOrchestrator(client, *session, stderr)
	res, err := orch.Start(ctx, orchestrator.StartArgs{
		Lead:       *lead,
		Model:      *model,
		Cwd:        *cwd,
		Title:      *title,
		NoUI:       *noUI,
		MaxWorkers: *maxWorkers,
	})
	if err != nil {
		fmt.Fprintf(stderr, "start failed: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, stderr, res)
	}
	fmt.Fprintf(stdout, "Started swarm %s (%s)\n", res.Swarm.SwarmID, res.Swarm.SwarmDir)
	fmt.Fprintf(stdout, "Lead: %s (%s)\n", res.LeadEngine, res.LeadTerminal)
	if res.Swarm.SupervisorTerminal != "" {
		fmt.Fprintf(stdout, "Supervisor: %s\n", res.Swarm.SupervisorTerminal)
	}
	if res.UI.Fallback != "" {
		fmt.Fprintln(stdout, res.UI.Fallback)
	}
	return 0
}

func cmdUI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("ui", stderr)
	swarmID := fs.String("swarm", "", "swarm identifier")
	cwd := fs.String("cwd", "", "project directory")
	_ = fs.Bool("pane", true, "open in a split pane")
	asJSON := fs.Bool("json", false, "output JSON")

	if _, err := parseReordered(fs, args); err != nil {
		return 2
	}
	orch := newOrchestrator(nil, "", stderr)
	res, err := orch.OpenUI(ctx, orchestrator.UIArgs{
		SwarmID: *swarmID,
		Cwd:     *cwd,
	})
	if err != nil {
		fmt.Fprintf(stderr, "ui failed: %v\n", err)
		return 1
	}
	if res.Warning != "" {
		fmt.Fprintf(stderr, "warning: %s\n", res.Warning)
	}
	if *asJSON {
		return writeJSON(stdout, stderr, res)
	}
	if res.Opened {
		fmt.Fprintf(stdout, "Opened caliper-swarm for %s\n", res.SwarmDir)
	} else if res.Fallback != "" {
		fmt.Fprintln(stdout, res.Fallback)
	}
	return 0
}

func cmdSwarm(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "Usage: caliper swarm <init|status|add|post|read|wait|switch|land|kill|close> [flags] [args]")
		return 2
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "init":
		return cmdSwarmInit(ctx, rest, stdout, stderr)
	case "status":
		return cmdSwarmStatus(rest, stdout, stderr)
	case "add":
		return cmdSwarmAdd(ctx, rest, stdout, stderr)
	case "post":
		return cmdSwarmPost(ctx, rest, stdout, stderr)
	case "read":
		return cmdSwarmRead(ctx, rest, stdout, stderr)
	case "wait":
		return cmdSwarmWait(ctx, rest, stdout, stderr)
	case "switch":
		return cmdSwarmSwitch(ctx, rest, stdout, stderr)
	case "land":
		return cmdSwarmLand(ctx, rest, stdout, stderr)
	case "kill":
		return cmdSwarmKill(ctx, rest, stdout, stderr)
	case "close":
		return cmdSwarmClose(ctx, rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown swarm subcommand: %s\n", sub)
		return 2
	}
}

func cmdSwarmInit(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("swarm init", stderr)
	swarmID := fs.String("swarm", "", "explicit swarm identifier")
	cwd := fs.String("cwd", "", "repository directory")
	lead := fs.String("lead", "", "coordinator member name")
	engine := fs.String("engine", "", "lead CLI engine id")
	model := fs.String("model", "", "lead model name")
	terminal := fs.String("terminal", "", "lead terminal address")
	maxWorkers := fs.Int("max-workers", 0, "maximum active workers")
	noSup := fs.Bool("no-supervisor", false, "skip spawning micro-supervisor")
	session := fs.String("session", "", "herdr-core session name")
	asJSON := fs.Bool("json", false, "output JSON")

	pos, err := parseReordered(fs, args)
	if err != nil {
		return 2
	}
	title := strings.TrimSpace(strings.Join(pos, " "))
	if title == "" {
		fmt.Fprintln(stderr, "swarm init requires a title")
		return 2
	}

	var client hc.Client
	skipSup := *noSup
	if !skipSup {
		c, dialErr := dialHC(ctx, *session)
		if dialErr != nil {
			fmt.Fprintf(stderr, "warning: herdr-core unavailable (%v); initializing swarm without micro-supervisor\n", dialErr)
			skipSup = true
		} else {
			client = c
			defer func() { _ = client.Close() }()
		}
	}

	orch := newOrchestrator(client, *session, stderr)
	res, err := orch.Init(ctx, orchestrator.InitArgs{
		Title:        title,
		SwarmID:      *swarmID,
		RepoDir:      *cwd,
		Coordinator:  *lead,
		LeadEngine:   *engine,
		LeadModel:    *model,
		LeadTerminal: *terminal,
		MaxWorkers:   *maxWorkers,
		NoSupervisor: skipSup,
	})
	if err != nil {
		fmt.Fprintf(stderr, "swarm init failed: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, stderr, res)
	}
	fmt.Fprintf(stdout, "Initialized swarm %s (%s)\n", res.SwarmID, res.SwarmDir)
	return 0
}

func cmdSwarmStatus(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("swarm status", stderr)
	swarmID := fs.String("swarm", "", "swarm identifier")
	cwd := fs.String("cwd", "", "project directory")
	asJSON := fs.Bool("json", false, "output JSON")

	if _, err := parseReordered(fs, args); err != nil {
		return 2
	}
	id := strings.TrimSpace(*swarmID)
	if id == "" && strings.TrimSpace(*cwd) == "" {
		id = strings.TrimSpace(os.Getenv(mcp.EnvSwarmID))
	}

	orch := newOrchestrator(nil, "", stderr)
	res, err := orch.StatusFor(id, *cwd)
	if err != nil {
		fmt.Fprintf(stderr, "swarm status failed: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, stderr, res)
	}
	if res.Snapshot == nil {
		fmt.Fprintln(stdout, "No active Caliper swarm.")
		return 0
	}
	snap := res.Snapshot
	fmt.Fprintf(stdout, "Swarm: %s (%s) [%s]\n", snap.Meta.Title, snap.Meta.SwarmID, snap.Meta.Status)
	fmt.Fprintf(stdout, "Dir: %s\n", res.SwarmDir)
	fmt.Fprintf(stdout, "Posts: %d | Pending deliveries: %d | Verified: %d | Unverified done: %d\n",
		snap.PostCount, len(snap.DeliveryQueue), snap.EvidenceSummary.VerifiedPosts, snap.EvidenceSummary.UnverifiedDone)
	for _, m := range snap.Members {
		wt := ""
		if m.WorktreePath != "" {
			wt = " wt=" + m.WorktreePath
		}
		fmt.Fprintf(stdout, "  %-16s %-10s %-10s %-10s read=%d post=%d%s\n",
			m.Name, m.Role, m.Engine, m.State, m.LastReadSeq, m.LastPostSeq, wt)
	}
	return 0
}

func cmdSwarmAdd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("swarm add", stderr)
	swarmID := fs.String("swarm", "", "swarm identifier")
	role := fs.String("role", "", "worker role (researcher|architect|engineer|reviewer|verifier)")
	engine := fs.String("engine", "", "CLI engine adapter id")
	model := fs.String("model", "", "optional model override")
	workspace := fs.String("workspace", "inherit", "workspace mode (inherit|worktree)")
	brief := fs.String("brief", "", "assignment brief or @path to read from file")
	from := fs.String("from", "", "caller member name")
	session := fs.String("session", "", "herdr-core session name")
	asJSON := fs.Bool("json", false, "output JSON")

	pos, err := parseReordered(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "swarm add requires exactly one member name")
		return 2
	}
	briefText, err := loadBriefValue(*brief)
	if err != nil {
		fmt.Fprintf(stderr, "load brief: %v\n", err)
		return 2
	}

	client, err := dialHC(ctx, *session)
	if err != nil {
		fmt.Fprintf(stderr, "connect to herdr-core: %v\n", err)
		return 1
	}
	defer func() { _ = client.Close() }()

	orch := newOrchestrator(client, *session, stderr)
	caller := mcp.CallerContext{
		SwarmID: firstNonEmpty(*swarmID, os.Getenv(mcp.EnvSwarmID)),
		Member:  firstNonEmpty(*from, os.Getenv(mcp.EnvMember), "coordinator"),
		Role:    mcp.RoleLead,
	}
	res, err := orch.Add(ctx, caller, mcp.AddArgs{
		Name:      pos[0],
		Role:      *role,
		Engine:    *engine,
		Model:     *model,
		Workspace: *workspace,
		Brief:     briefText,
	})
	if err != nil {
		fmt.Fprintf(stderr, "swarm add failed: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, stderr, res)
	}
	addRes := res.(orchestrator.AddResult)
	fmt.Fprintf(stdout, "Added %s (%s/%s) terminal=%s brief=#%d\n",
		addRes.Member.Name, addRes.Member.Role, addRes.Member.Engine, addRes.Member.Terminal, addRes.Post.Seq)
	return 0
}

func cmdSwarmPost(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("swarm post", stderr)
	swarmID := fs.String("swarm", "", "swarm identifier")
	from := fs.String("from", "", "sender member name")
	kind := fs.String("kind", board.KindUpdate, "post kind (brief|update|question|blocker|done|verdict|system)")
	asJSON := fs.Bool("json", false, "output JSON")
	var mentions multiStringFlag
	var refs multiIntFlag
	fs.Var(&mentions, "mention", "mention target (repeatable)")
	fs.Var(&refs, "ref", "referenced post seq (repeatable)")

	pos, err := parseReordered(fs, args)
	if err != nil {
		return 2
	}
	body := strings.TrimSpace(strings.Join(pos, " "))
	if body == "" {
		fmt.Fprintln(stderr, "swarm post requires message text")
		return 2
	}

	orch := newOrchestrator(nil, "", stderr)
	caller := mcp.CallerContext{
		SwarmID: firstNonEmpty(*swarmID, os.Getenv(mcp.EnvSwarmID)),
		Member:  firstNonEmpty(*from, os.Getenv(mcp.EnvMember), "coordinator"),
		Role:    firstNonEmpty(os.Getenv(mcp.EnvRole), mcp.RoleLead),
	}
	res, err := orch.Post(ctx, caller, mcp.PostArgs{
		Kind:     *kind,
		Body:     body,
		Mentions: mentions,
		Refs:     refs,
	})
	if err != nil {
		fmt.Fprintf(stderr, "swarm post failed: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, stderr, res)
	}
	post := res.(board.Post)
	fmt.Fprintf(stdout, "Posted #%d [%s] from %s\n", post.Seq, post.Kind, post.From)
	return 0
}

func cmdSwarmRead(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("swarm read", stderr)
	swarmID := fs.String("swarm", "", "swarm identifier")
	member := fs.String("member", "", "reader member name")
	since := fs.Int("since", 0, "return posts strictly after this seq")
	seqsRaw := fs.String("seqs", "", "comma-separated post sequence numbers")
	limit := fs.Int("limit", 0, "maximum posts to return")
	asJSON := fs.Bool("json", false, "output JSON")

	if _, err := parseReordered(fs, args); err != nil {
		return 2
	}
	seqs, err := parseSeqList(*seqsRaw)
	if err != nil {
		fmt.Fprintf(stderr, "invalid --seqs: %v\n", err)
		return 2
	}

	orch := newOrchestrator(nil, "", stderr)
	caller := mcp.CallerContext{
		SwarmID: firstNonEmpty(*swarmID, os.Getenv(mcp.EnvSwarmID)),
		Member:  firstNonEmpty(*member, os.Getenv(mcp.EnvMember)),
	}
	res, err := orch.Read(ctx, caller, mcp.ReadArgs{
		Since: *since,
		Seqs:  seqs,
		Limit: *limit,
	})
	if err != nil {
		fmt.Fprintf(stderr, "swarm read failed: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, stderr, res)
	}
	readRes := res.(orchestrator.ReadResult)
	for _, p := range readRes.Posts {
		fmt.Fprintf(stdout, "#%d [%s] %s: %s\n", p.Seq, p.Kind, p.From, p.Body)
	}
	return 0
}

func cmdSwarmWait(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("swarm wait", stderr)
	swarmID := fs.String("swarm", "", "swarm identifier")
	member := fs.String("member", "", "caller member name")
	since := fs.Int("since", 0, "wait for posts strictly after this seq")
	mentionsOnly := fs.Bool("mentions-only", true, "wake only for @member or @all")
	timeoutSec := fs.Int("timeout", 60, "maximum seconds to wait")
	asJSON := fs.Bool("json", false, "output JSON")

	if _, err := parseReordered(fs, args); err != nil {
		return 2
	}
	orch := newOrchestrator(nil, "", stderr)
	caller := mcp.CallerContext{
		SwarmID: firstNonEmpty(*swarmID, os.Getenv(mcp.EnvSwarmID)),
		Member:  firstNonEmpty(*member, os.Getenv(mcp.EnvMember)),
	}
	mo := *mentionsOnly
	res, err := orch.Wait(ctx, caller, mcp.WaitArgs{
		Since:        *since,
		MentionsOnly: &mo,
		TimeoutSec:   *timeoutSec,
	})
	if err != nil {
		fmt.Fprintf(stderr, "swarm wait failed: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, stderr, res)
	}
	waitRes := res.(orchestrator.WaitResult)
	fmt.Fprintf(stdout, "status=%s since=%d posts=%d\n", waitRes.Status, waitRes.Since, len(waitRes.Posts))
	for _, p := range waitRes.Posts {
		fmt.Fprintf(stdout, "#%d [%s] %s: %s\n", p.Seq, p.Kind, p.From, p.Body)
	}
	return 0
}

func cmdSwarmSwitch(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("swarm switch", stderr)
	swarmID := fs.String("swarm", "", "swarm identifier")
	engine := fs.String("engine", "", "target CLI engine adapter id")
	model := fs.String("model", "", "optional model override")
	reason := fs.String("reason", "engine switch", "reason for switching")
	session := fs.String("session", "", "herdr-core session name")
	asJSON := fs.Bool("json", false, "output JSON")

	pos, err := parseReordered(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "swarm switch requires exactly one member name")
		return 2
	}

	client, err := dialHC(ctx, *session)
	if err != nil {
		fmt.Fprintf(stderr, "connect to herdr-core: %v\n", err)
		return 1
	}
	defer func() { _ = client.Close() }()

	orch := newOrchestrator(client, *session, stderr)
	caller := mcp.CallerContext{
		SwarmID: firstNonEmpty(*swarmID, os.Getenv(mcp.EnvSwarmID)),
		Member:  firstNonEmpty(os.Getenv(mcp.EnvMember), "coordinator"),
		Role:    mcp.RoleLead,
	}
	res, err := orch.Switch(ctx, caller, mcp.SwitchArgs{
		Name:   pos[0],
		Engine: *engine,
		Model:  *model,
		Reason: *reason,
	})
	if err != nil {
		fmt.Fprintf(stderr, "swarm switch failed: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, stderr, res)
	}
	m := res.(board.Member)
	fmt.Fprintf(stdout, "Switched %s to %s (terminal=%s last_read=%d)\n", m.Name, m.Engine, m.Terminal, m.LastReadSeq)
	return 0
}

func cmdSwarmLand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("swarm land", stderr)
	swarmID := fs.String("swarm", "", "swarm identifier")
	dryRun := fs.Bool("dry-run", false, "check patch application without modifying main checkout")
	asJSON := fs.Bool("json", false, "output JSON")

	pos, err := parseReordered(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "swarm land requires exactly one member name")
		return 2
	}

	orch := newOrchestrator(nil, "", stderr)
	caller := mcp.CallerContext{
		SwarmID: firstNonEmpty(*swarmID, os.Getenv(mcp.EnvSwarmID)),
		Member:  firstNonEmpty(os.Getenv(mcp.EnvMember), "coordinator"),
		Role:    mcp.RoleLead,
	}
	res, err := orch.Land(ctx, caller, mcp.LandArgs{
		Name:   pos[0],
		DryRun: *dryRun,
	})
	if err != nil {
		fmt.Fprintf(stderr, "swarm land failed: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, stderr, res)
	}
	fmt.Fprintf(stdout, "Landed %s (dry_run=%v)\n", pos[0], *dryRun)
	return 0
}

func cmdSwarmKill(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("swarm kill", stderr)
	swarmID := fs.String("swarm", "", "swarm identifier")
	force := fs.Bool("force", false, "discard dirty unlanded worktree")
	session := fs.String("session", "", "herdr-core session name")
	asJSON := fs.Bool("json", false, "output JSON")

	pos, err := parseReordered(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "swarm kill requires exactly one member name")
		return 2
	}

	var client hc.Client
	if c, dialErr := dialHC(ctx, *session); dialErr == nil {
		client = c
		defer func() { _ = client.Close() }()
	}

	orch := newOrchestrator(client, *session, stderr)
	caller := mcp.CallerContext{
		SwarmID: firstNonEmpty(*swarmID, os.Getenv(mcp.EnvSwarmID)),
		Member:  firstNonEmpty(os.Getenv(mcp.EnvMember), "coordinator"),
		Role:    mcp.RoleLead,
	}
	res, err := orch.Kill(ctx, caller, mcp.KillArgs{
		Name:  pos[0],
		Force: *force,
	})
	if err != nil {
		fmt.Fprintf(stderr, "swarm kill failed: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, stderr, res)
	}
	killRes := res.(orchestrator.KillResult)
	fmt.Fprintf(stdout, "Killed %s (worktree_removed=%v)\n", killRes.Name, killRes.WorktreeRemoved)
	return 0
}

func cmdSwarmClose(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("swarm close", stderr)
	swarmID := fs.String("swarm", "", "swarm identifier")
	cwd := fs.String("cwd", "", "project directory")
	force := fs.Bool("force", false, "discard dirty unlanded worktrees")
	reason := fs.String("reason", "", "close reason")
	session := fs.String("session", "", "herdr-core session name")
	asJSON := fs.Bool("json", false, "output JSON")

	if _, err := parseReordered(fs, args); err != nil {
		return 2
	}

	var client hc.Client
	if c, dialErr := dialHC(ctx, *session); dialErr == nil {
		client = c
		defer func() { _ = client.Close() }()
	}

	orch := newOrchestrator(client, *session, stderr)
	res, err := orch.Close(ctx, orchestrator.CloseArgs{
		SwarmID: firstNonEmpty(*swarmID, os.Getenv(mcp.EnvSwarmID)),
		Cwd:     *cwd,
		Force:   *force,
		Reason:  *reason,
	})
	if err != nil {
		fmt.Fprintf(stderr, "swarm close failed: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, stderr, res)
	}
	fmt.Fprintf(stdout, "Closed swarm %s\n", res.SwarmID)
	return 0
}

func cmdMCP(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("mcp", stderr)
	session := fs.String("session", "", "herdr-core session name")
	if _, err := parseReordered(fs, args); err != nil {
		return 2
	}

	var client hc.Client
	if c, err := dialHC(ctx, *session); err == nil {
		client = c
		defer func() { _ = client.Close() }()
	}

	orch := newOrchestrator(client, *session, stderr)
	srv := mcp.NewServer(orch, mcp.CallerFromEnv())
	if err := srv.Serve(ctx, stdin, stdout); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(stderr, "mcp server error: %v\n", err)
		return 1
	}
	return 0
}

func cmdSupervise(ctx context.Context, args []string, stderr io.Writer) int {
	fs := newFlagSet("supervise", stderr)
	swarmID := fs.String("swarm", "", "swarm identifier")
	session := fs.String("session", "", "herdr-core session name")
	pollMS := fs.Int("poll-ms", 500, "poll interval in milliseconds")
	idleGrace := fs.Duration("idle-grace", 0, "idle grace before auto-close")
	stallThreshold := fs.Duration("stall-threshold", 0, "stall detection threshold")

	if _, err := parseReordered(fs, args); err != nil {
		return 2
	}
	id := firstNonEmpty(*swarmID, os.Getenv(mcp.EnvSwarmID))
	if id == "" {
		fmt.Fprintln(stderr, "supervise requires --swarm <id>")
		return 2
	}

	stateRoot, err := board.DefaultStateRoot()
	if err != nil {
		fmt.Fprintf(stderr, "resolve state root: %v\n", err)
		return 1
	}
	store, err := board.OpenSwarm(stateRoot, id)
	if err != nil {
		fmt.Fprintf(stderr, "open swarm %s: %v\n", id, err)
		return 1
	}
	sess := strings.TrimSpace(*session)
	if sess == "" {
		if meta, metaErr := store.GetMeta(); metaErr == nil && meta.HCSession != "" {
			sess = meta.HCSession
		}
	}

	client, err := dialHC(ctx, sess)
	if err != nil {
		fmt.Fprintf(stderr, "connect to herdr-core: %v\n", err)
		return 1
	}
	defer func() { _ = client.Close() }()

	sup, err := supervisor.New(supervisor.Config{
		SwarmID:        id,
		Store:          store,
		HC:             client,
		PollInterval:   time.Duration(*pollMS) * time.Millisecond,
		IdleGrace:      *idleGrace,
		StallThreshold: *stallThreshold,
	})
	if err != nil {
		fmt.Fprintf(stderr, "init supervisor: %v\n", err)
		return 1
	}
	if err := sup.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(stderr, "supervisor error: %v\n", err)
		return 1
	}
	return 0
}

func newOrchestrator(client hc.Client, session string, stderr io.Writer) *orchestrator.Orchestrator {
	ovPath, _ := adapter.DefaultOverridesPath()
	ov, _ := adapter.LoadOverrides(ovPath)
	reg := adapter.NewRegistry(ov)
	stateRoot, _ := board.DefaultStateRoot()
	return orchestrator.New(orchestrator.Options{
		StateRoot: stateRoot,
		HC:        client,
		Registry:  reg,
		HCSession: session,
		Warn:      stderr,
	})
}

func dialHC(ctx context.Context, session string) (hc.Client, error) {
	dialCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	client, sockErr := hc.NewSocketClient(dialCtx, session)
	if sockErr == nil {
		return client, nil
	}
	if hcBin, err := exec.LookPath("hc"); err == nil {
		connClient, connErr := hc.NewConnectClient(ctx, hcBin, session)
		if connErr == nil {
			return connClient, nil
		}
		return nil, fmt.Errorf("socket: %v; hc connect: %w", sockErr, connErr)
	}
	return nil, sockErr
}

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

type boolFlag interface {
	IsBoolFlag() bool
}

// parseReordered moves flags ahead of positional arguments while respecting the
// FlagSet's bool vs value flag definitions and the "--" terminator.
func parseReordered(fs *flag.FlagSet, args []string) ([]string, error) {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if len(arg) > 1 && arg[0] == '-' {
			name := strings.TrimLeft(arg, "-")
			hasEq := false
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				name = name[:eq]
				hasEq = true
			}
			flags = append(flags, arg)
			if !hasEq {
				if f := fs.Lookup(name); f != nil {
					if bf, ok := f.Value.(boolFlag); !ok || !bf.IsBoolFlag() {
						if i+1 < len(args) {
							i++
							flags = append(flags, args[i])
						}
					}
				}
			}
			continue
		}
		positional = append(positional, arg)
	}
	reordered := make([]string, 0, len(flags)+len(positional))
	reordered = append(reordered, flags...)
	reordered = append(reordered, positional...)
	if err := fs.Parse(reordered); err != nil {
		return nil, err
	}
	return fs.Args(), nil
}

func loadBriefValue(raw string) (string, error) {
	if strings.HasPrefix(raw, "@") && len(raw) > 1 {
		data, err := os.ReadFile(raw[1:])
		if err != nil {
			return "", err
		}
		return string(data), nil
	}
	return raw, nil
}

func parseSeqList(raw string) ([]int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		s := strings.TrimSpace(p)
		if s == "" {
			continue
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("invalid seq %q", p)
		}
		out = append(out, n)
	}
	return out, nil
}

func writeJSON(stdout, stderr io.Writer, v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(stderr, "encode json: %v\n", err)
		return 1
	}
	return 0
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

type multiStringFlag []string

func (m *multiStringFlag) String() string { return strings.Join(*m, ",") }
func (m *multiStringFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

type multiIntFlag []int

func (m *multiIntFlag) String() string {
	parts := make([]string, len(*m))
	for i, n := range *m {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ",")
}

func (m *multiIntFlag) Set(v string) error {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 1 {
		return fmt.Errorf("invalid sequence number %q", v)
	}
	*m = append(*m, n)
	return nil
}
