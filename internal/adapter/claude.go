package adapter

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
)

type claudeAdapter struct {
	override Override
}

func newClaudeAdapter(ov Override) Adapter {
	return &claudeAdapter{override: ov}
}

func (a *claudeAdapter) ID() string { return "claude" }
func (a *claudeAdapter) Wave() int  { return 1 }

func (a *claudeAdapter) Capabilities() Capabilities {
	return Capabilities{
		NativeOSC7501:      true,
		EphemeralMCPFlag:   true,
		MCPInReadonly:      MCPReadonlyYes,
		NoShellInReadonly:  false,
		ReadsAgentsMD:      true,
		IsCmdShimOnWindows: false,
		SupportsDisableSub: true,
	}
}

func (a *claudeAdapter) Detect(ctx context.Context) DetectResult {
	res := DetectResult{
		ID:         a.ID(),
		Wave:       a.Wave(),
		AuthStatus: AuthUnknown,
		DoctorCmd:  "claude auth status && claude doctor",
	}

	bin, ok := resolveBinary("claude", a.override.Binary)
	if !ok {
		res.Hint = "Install Claude Code CLI and run: claude auth login"
		return res
	}
	res.Installed = true
	res.Binary = bin
	res.Version = probeVersion(ctx, bin)

	stdout, stderr, exitCode, err := runProbe(ctx, defaultProbeTimeout, bin, "auth", "status")
	status, detail := parseClaudeAuthStatus(stdout, stderr, exitCode, err)
	res.AuthStatus = status
	res.AuthDetail = detail
	if status == AuthUnauthenticated {
		res.Hint = "Authenticate Claude Code CLI with: claude auth login"
	} else if status == AuthUnknown {
		res.Hint = "Run: claude auth status"
	}

	if docOut, _, docCode, docErr := runProbe(ctx, defaultProbeTimeout, bin, "doctor"); docErr == nil && docCode == 0 {
		if line := sanitizeDetail(docOut); line != "" {
			if res.AuthDetail != "" {
				res.AuthDetail += "; " + line
			} else {
				res.AuthDetail = line
			}
		}
	}
	return res
}

func parseClaudeAuthStatus(stdout, stderr string, exitCode int, err error) (string, string) {
	trimmed := strings.TrimSpace(stdout)
	if strings.HasPrefix(trimmed, "{") {
		var payload struct {
			LoggedIn *bool  `json:"loggedIn"`
			AuthType string `json:"authMethod"`
		}
		if json.Unmarshal([]byte(trimmed), &payload) == nil && payload.LoggedIn != nil {
			if *payload.LoggedIn {
				detail := "logged in"
				if payload.AuthType != "" {
					detail = "logged in (" + sanitizeDetail(payload.AuthType) + ")"
				}
				return AuthOK, detail
			}
			return AuthUnauthenticated, "not logged in"
		}
	}

	detail := sanitizeDetail(stdout)
	if detail == "" {
		detail = sanitizeDetail(stderr)
	}
	switch {
	case err == nil && exitCode == 0:
		return AuthOK, detail
	case exitCode > 0:
		return AuthUnauthenticated, detail
	default:
		if detail == "" && err != nil {
			detail = sanitizeDetail(err.Error())
		}
		return AuthUnknown, detail
	}
}

func (a *claudeAdapter) BuildLaunch(req LaunchRequest) (LaunchSpec, error) {
	if err := validateMode(req.Mode); err != nil {
		return LaunchSpec{}, err
	}
	ov := mergeOverrides(a.override, req.Override)
	bin := effectiveBinary("claude", ov)

	argv := []string{bin}
	if req.Mode.IsReadonly() {
		argv = append(argv, "--permission-mode", "plan", "--disallowedTools", "Agent,Edit,Write,NotebookEdit")
	} else {
		argv = append(argv, "--permission-mode", "acceptEdits", "--disallowedTools", "Agent")
	}

	if req.MCPConfigPath != "" {
		argv = append(argv, "--mcp-config", req.MCPConfigPath, "--strict-mcp-config")
	}
	if model := effectiveModel(req.Model, ov); model != "" {
		argv = append(argv, "--model", model)
	}
	if effort := effectiveEffort(req.Effort, ov); effort != "" {
		argv = append(argv, "--effort", effort)
	}

	argv = append(argv, ov.ExtraArgs...)
	argv = append(argv, req.ExtraArgs...)
	if req.Brief != "" {
		argv = append(argv, req.Brief)
	}

	return LaunchSpec{
		Argv: argv,
		Env:  cloneEnv(req.Env),
		Cwd:  req.Cwd,
	}, nil
}

func (a *claudeAdapter) SetupMCP(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(home, ".claude.json")
	entry := buildStdioMCPEntry(resolveCaliperBin(opts.BinaryPath), true)
	return mergeJSONServer(cfgPath, []string{"mcpServers"}, "caliper", entry, 0o600, opts.DryRun)
}

func (a *claudeAdapter) SetupSkill(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	return installSkills(filepath.Join(home, ".claude", "skills"), opts)
}

func (a *claudeAdapter) Uninstall(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(home, ".claude.json")
	if err := removeJSONServer(cfgPath, []string{"mcpServers"}, "caliper", 0o600, opts.DryRun); err != nil {
		return err
	}
	return uninstallSkills(filepath.Join(home, ".claude", "skills"), opts)
}
