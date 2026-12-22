package adapter

import (
	"context"
	"path/filepath"
)

type opencodeAdapter struct {
	override Override
}

func newOpenCodeAdapter(ov Override) Adapter {
	return &opencodeAdapter{override: ov}
}

func (a *opencodeAdapter) ID() string { return "opencode" }
func (a *opencodeAdapter) Wave() int  { return 1 }

func (a *opencodeAdapter) Capabilities() Capabilities {
	return Capabilities{
		NativeOSC7501:      true,
		EphemeralMCPFlag:   false,
		MCPInReadonly:      MCPReadonlyYes,
		NoShellInReadonly:  false,
		ReadsAgentsMD:      true,
		IsCmdShimOnWindows: false,
		SupportsDisableSub: false,
	}
}

func (a *opencodeAdapter) Detect(ctx context.Context) DetectResult {
	res := DetectResult{
		ID:         a.ID(),
		Wave:       a.Wave(),
		AuthStatus: AuthUnknown,
		DoctorCmd:  "opencode auth",
	}

	bin, ok := resolveBinary("opencode", a.override.Binary)
	if !ok {
		res.Hint = "Install OpenCode CLI and run: opencode auth"
		return res
	}
	res.Installed = true
	res.Binary = bin
	res.Version = probeVersion(ctx, bin)

	// Avoid running `opencode auth` directly because its non-interactive status
	// exit code is unverified and may block waiting for terminal input.
	res.AuthStatus = AuthUnknown
	res.AuthDetail = "binary found; non-interactive opencode auth probe skipped"
	res.Hint = "Verify credentials manually with: opencode auth"
	return res
}

func (a *opencodeAdapter) BuildLaunch(req LaunchRequest) (LaunchSpec, error) {
	if err := validateMode(req.Mode); err != nil {
		return LaunchSpec{}, err
	}
	ov := mergeOverrides(a.override, req.Override)
	bin := effectiveBinary("opencode", ov)

	extraArgs := make([]string, 0, len(ov.ExtraArgs)+len(req.ExtraArgs))
	extraArgs = append(extraArgs, ov.ExtraArgs...)
	extraArgs = append(extraArgs, req.ExtraArgs...)

	// Always pass --standalone to avoid attaching to or replacing a shared background server.
	argv := []string{bin, "--standalone"}

	// V2 cli-rs --agent syntax can be customized via adapters.toml extra_args.
	if !hasFlag(extraArgs, "--agent") {
		if req.Mode.IsReadonly() {
			argv = append(argv, "--agent", "plan")
		} else {
			argv = append(argv, "--agent", "build")
		}
	}

	if model := effectiveModel(req.Model, ov); model != "" {
		argv = append(argv, "--model", model)
	}

	argv = append(argv, extraArgs...)
	if req.Brief != "" {
		argv = append(argv, req.Brief)
	}

	return LaunchSpec{
		Argv: argv,
		Env:  cloneEnv(req.Env),
		Cwd:  req.Cwd,
	}, nil
}

// SetupMCP registers caliper under mcp.servers.caliper in ~/.config/opencode/opencode.json
// using OpenCode's local MCP schema: {"type":"local","command":[bin,"mcp"],"enabled":true}.
func (a *opencodeAdapter) SetupMCP(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(home, ".config", "opencode", "opencode.json")
	entry := map[string]any{
		"type":    "local",
		"command": []any{resolveCaliperBin(opts.BinaryPath), "mcp"},
		"enabled": true,
	}
	return mergeJSONServer(cfgPath, []string{"mcp", "servers"}, "caliper", entry, 0o600, opts.DryRun)
}

func (a *opencodeAdapter) SetupSkill(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	return installSkills(filepath.Join(home, ".agents", "skills"), opts)
}

func (a *opencodeAdapter) Uninstall(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := removeJSONServer(cfgPath, []string{"mcp", "servers"}, "caliper", 0o600, opts.DryRun); err != nil {
		return err
	}
	return uninstallSkills(filepath.Join(home, ".agents", "skills"), opts)
}
