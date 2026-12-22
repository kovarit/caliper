package adapter

import (
	"context"
	"path/filepath"
)

type agyAdapter struct {
	override Override
}

func newAgyAdapter(ov Override) Adapter {
	return &agyAdapter{override: ov}
}

func (a *agyAdapter) ID() string { return "agy" }
func (a *agyAdapter) Wave() int  { return 1 }

func (a *agyAdapter) Capabilities() Capabilities {
	return Capabilities{
		NativeOSC7501:      true,
		EphemeralMCPFlag:   false,
		MCPInReadonly:      MCPReadonlyAllowlistRequired,
		NoShellInReadonly:  true,
		ReadsAgentsMD:      true,
		IsCmdShimOnWindows: false,
		SupportsDisableSub: false,
	}
}

func (a *agyAdapter) Detect(ctx context.Context) DetectResult {
	res := DetectResult{
		ID:         a.ID(),
		Wave:       a.Wave(),
		AuthStatus: AuthUnknown,
		DoctorCmd:  "agy login --status",
	}

	bin, ok := resolveBinary("agy", a.override.Binary)
	if !ok {
		res.Hint = "Install Antigravity CLI (agy) and run: agy login"
		return res
	}
	res.Installed = true
	res.Binary = bin
	res.Version = probeVersion(ctx, bin)

	stdout, stderr, exitCode, err := runProbe(ctx, defaultProbeTimeout, bin, "login", "--status")
	detail := sanitizeDetail(stdout)
	if detail == "" {
		detail = sanitizeDetail(stderr)
	}
	switch {
	case err == nil && exitCode == 0:
		res.AuthStatus = AuthOK
		res.AuthDetail = detail
	case exitCode > 0:
		res.AuthStatus = AuthUnauthenticated
		res.AuthDetail = detail
		res.Hint = "Authenticate Antigravity CLI with: agy login"
	default:
		res.AuthStatus = AuthUnknown
		if detail != "" {
			res.AuthDetail = detail
		} else if err != nil {
			res.AuthDetail = sanitizeDetail(err.Error())
		}
		res.Hint = "Run: agy login --status"
	}
	return res
}

func (a *agyAdapter) BuildLaunch(req LaunchRequest) (LaunchSpec, error) {
	if err := validateMode(req.Mode); err != nil {
		return LaunchSpec{}, err
	}
	ov := mergeOverrides(a.override, req.Override)
	bin := effectiveBinary("agy", ov)

	argv := []string{bin}
	if req.Mode.IsReadonly() {
		argv = append(argv, "--mode", "plan")
	} else {
		// Avoid --mode auto because business/enterprise tiers fall back to default.
		argv = append(argv, "--mode", "accept-edits")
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
		argv = append(argv, "-i", req.Brief)
	}

	return LaunchSpec{
		Argv: argv,
		Env:  cloneEnv(req.Env),
		Cwd:  req.Cwd,
	}, nil
}

func (a *agyAdapter) SetupMCP(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(home, ".gemini", "config", "mcp_config.json")
	entry := buildStdioMCPEntry(resolveCaliperBin(opts.BinaryPath), false)
	return mergeJSONServer(cfgPath, []string{"mcpServers"}, "caliper", entry, 0o600, opts.DryRun)
}

func (a *agyAdapter) SetupSkill(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	// ~/.gemini/config/skills/ takes precedence over ~/.agents/skills/ for agy.
	return installSkills(filepath.Join(home, ".gemini", "config", "skills"), opts)
}

func (a *agyAdapter) Uninstall(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(home, ".gemini", "config", "mcp_config.json")
	if err := removeJSONServer(cfgPath, []string{"mcpServers"}, "caliper", 0o600, opts.DryRun); err != nil {
		return err
	}
	return uninstallSkills(filepath.Join(home, ".gemini", "config", "skills"), opts)
}
