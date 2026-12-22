package adapter

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type geminiAdapter struct {
	override Override
	targetOS string
}

func newGeminiAdapter(ov Override) Adapter {
	return &geminiAdapter{override: ov, targetOS: runtime.GOOS}
}

func (a *geminiAdapter) ID() string { return "gemini" }
func (a *geminiAdapter) Wave() int  { return 2 }

func (a *geminiAdapter) Capabilities() Capabilities {
	return Capabilities{
		NativeOSC7501:      false,
		EphemeralMCPFlag:   false,
		MCPInReadonly:      MCPReadonlyReadonlyOnly,
		NoShellInReadonly:  false,
		ReadsAgentsMD:      false,
		IsCmdShimOnWindows: true,
		SupportsDisableSub: false,
	}
}

func (a *geminiAdapter) Detect(ctx context.Context) DetectResult {
	res := DetectResult{
		ID:         a.ID(),
		Wave:       a.Wave(),
		AuthStatus: AuthUnknown,
		DoctorCmd:  "gemini --version (check GEMINI_API_KEY env)",
	}

	bin, ok := resolveBinary("gemini", a.override.Binary)
	if !ok {
		res.Hint = "Install Gemini CLI and configure GEMINI_API_KEY (or Enterprise Code Assist)"
		return res
	}
	res.Installed = true
	res.Binary = bin
	res.Version = probeVersion(ctx, bin)

	if strings.TrimSpace(os.Getenv("GEMINI_API_KEY")) != "" {
		res.AuthStatus = AuthOK
		res.AuthDetail = "GEMINI_API_KEY is set"
	} else {
		res.AuthStatus = AuthUnknown
		res.AuthDetail = "GEMINI_API_KEY not set; non-interactive Enterprise auth not probed"
		res.Hint = "Set GEMINI_API_KEY (paid API key) or configure Enterprise Code Assist"
	}
	return res
}

func (a *geminiAdapter) BuildLaunch(req LaunchRequest) (LaunchSpec, error) {
	if err := validateMode(req.Mode); err != nil {
		return LaunchSpec{}, err
	}
	ov := mergeOverrides(a.override, req.Override)
	bin := effectiveBinary("gemini", ov)

	extraArgs := make([]string, 0, len(ov.ExtraArgs)+len(req.ExtraArgs))
	extraArgs = append(extraArgs, ov.ExtraArgs...)
	extraArgs = append(extraArgs, req.ExtraArgs...)

	isCmdShim := a.targetOS == "windows" || isWindowsCmdShimPath(bin)
	if isCmdShim {
		if containsUnsafeCmdChars(req.Brief) {
			return LaunchSpec{}, errors.New("gemini Windows .cmd shim rejects inline brief containing CR, LF, or NUL; transfer the brief with hc put and pass a single-line pointer")
		}
		for _, arg := range extraArgs {
			if containsUnsafeCmdChars(arg) {
				return LaunchSpec{}, errors.New("gemini Windows .cmd shim rejects argument containing CR, LF, or NUL; transfer content with hc put instead")
			}
		}
	} else if strings.ContainsRune(req.Brief, 0) {
		return LaunchSpec{}, errors.New("gemini inline brief must not contain NUL byte")
	}

	argv := []string{bin}
	if req.Mode.IsReadonly() {
		argv = append(argv, "--approval-mode", "plan", "--skip-trust", "--allowed-mcp-server-names", "caliper")
	} else {
		argv = append(argv, "--approval-mode", "default", "--skip-trust", "--allowed-mcp-server-names", "caliper")
	}

	if model := effectiveModel(req.Model, ov); model != "" {
		argv = append(argv, "-m", model)
	}

	argv = append(argv, extraArgs...)
	if req.Brief != "" {
		argv = append(argv, "-i", req.Brief)
	}

	return LaunchSpec{
		Argv: argv,
		Env:  cloneEnv(req.Env),
		Cwd:  req.Cwd,
	}, nil
}

func (a *geminiAdapter) SetupMCP(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(home, ".gemini", "settings.json")
	entry := buildStdioMCPEntry(resolveCaliperBin(opts.BinaryPath), false)
	return mergeJSONServer(cfgPath, []string{"mcpServers"}, "caliper", entry, 0o600, opts.DryRun)
}

func (a *geminiAdapter) SetupSkill(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	return installSkills(filepath.Join(home, ".agents", "skills"), opts)
}

func (a *geminiAdapter) Uninstall(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(home, ".gemini", "settings.json")
	if err := removeJSONServer(cfgPath, []string{"mcpServers"}, "caliper", 0o600, opts.DryRun); err != nil {
		return err
	}
	return uninstallSkills(filepath.Join(home, ".agents", "skills"), opts)
}
