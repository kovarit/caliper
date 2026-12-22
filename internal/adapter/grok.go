package adapter

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

type grokAdapter struct {
	override Override
}

func newGrokAdapter(ov Override) Adapter {
	return &grokAdapter{override: ov}
}

func (a *grokAdapter) ID() string { return "grok" }
func (a *grokAdapter) Wave() int  { return 2 }

func (a *grokAdapter) Capabilities() Capabilities {
	return Capabilities{
		NativeOSC7501:      false,
		EphemeralMCPFlag:   false,
		MCPInReadonly:      MCPReadonlyRisky,
		NoShellInReadonly:  false,
		ReadsAgentsMD:      true,
		IsCmdShimOnWindows: false,
		SupportsDisableSub: true,
	}
}

func (a *grokAdapter) Detect(ctx context.Context) DetectResult {
	res := DetectResult{
		ID:         a.ID(),
		Wave:       a.Wave(),
		AuthStatus: AuthUnknown,
		DoctorCmd:  "grok doctor --json",
	}

	bin, ok := resolveBinary("grok", a.override.Binary)
	if !ok {
		res.Hint = "Install official xai-org/grok-build CLI and set XAI_API_KEY"
		return res
	}
	res.Installed = true
	res.Binary = bin
	res.Version = probeVersion(ctx, bin)

	if strings.TrimSpace(os.Getenv("XAI_API_KEY")) != "" {
		res.AuthStatus = AuthOK
		res.AuthDetail = "XAI_API_KEY is set"
	} else if home, err := os.UserHomeDir(); err == nil {
		authPath := filepath.Join(home, ".grok", "auth.json")
		if info, statErr := os.Stat(authPath); statErr == nil && !info.IsDir() && info.Size() > 0 {
			res.AuthStatus = AuthOK
			res.AuthDetail = "~/.grok/auth.json present"
		} else {
			res.AuthStatus = AuthUnauthenticated
			res.AuthDetail = "no XAI_API_KEY or ~/.grok/auth.json found"
			res.Hint = "Set XAI_API_KEY or sign in to create ~/.grok/auth.json"
		}
	} else {
		res.AuthStatus = AuthUnknown
		res.AuthDetail = "XAI_API_KEY not set and home directory unavailable"
	}

	if docOut, _, docCode, docErr := runProbe(ctx, defaultProbeTimeout, bin, "doctor", "--json"); docErr == nil && docCode == 0 {
		if summary := summarizeJSONDoctor(docOut); summary != "" {
			res.AuthDetail += "; " + summary
		}
	}
	return res
}

func (a *grokAdapter) BuildLaunch(req LaunchRequest) (LaunchSpec, error) {
	if err := validateMode(req.Mode); err != nil {
		return LaunchSpec{}, err
	}
	ov := mergeOverrides(a.override, req.Override)
	bin := effectiveBinary("grok", ov)

	// Always include --no-subagents so subagents cannot bypass plan/sandbox mode.
	argv := []string{bin}
	if req.Mode.IsReadonly() {
		argv = append(argv, "--permission-mode", "plan", "--sandbox", "read-only", "--no-subagents", "--no-memory")
	} else {
		argv = append(argv, "--permission-mode", "default", "--sandbox", "workspace", "--no-subagents")
	}

	if model := effectiveModel(req.Model, ov); model != "" {
		argv = append(argv, "-m", model)
	}
	if effort := effectiveEffort(req.Effort, ov); effort != "" {
		argv = append(argv, "--reasoning-effort", effort)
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

func (a *grokAdapter) SetupMCP(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(home, ".grok", "config.toml")
	block := formatTOMLMCPBlock(resolveCaliperBin(opts.BinaryPath))
	return upsertMarkedBlock(cfgPath, MarkerStart, MarkerEnd, block, opts.DryRun)
}

func (a *grokAdapter) SetupSkill(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	return installSkills(filepath.Join(home, ".agents", "skills"), opts)
}

func (a *grokAdapter) Uninstall(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(home, ".grok", "config.toml")
	if err := removeMarkedBlock(cfgPath, MarkerStart, MarkerEnd, opts.DryRun); err != nil {
		return err
	}
	return uninstallSkills(filepath.Join(home, ".agents", "skills"), opts)
}
