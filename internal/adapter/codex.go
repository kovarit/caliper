package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

type codexAdapter struct {
	override Override
}

func newCodexAdapter(ov Override) Adapter {
	return &codexAdapter{override: ov}
}

func (a *codexAdapter) ID() string { return "codex" }
func (a *codexAdapter) Wave() int  { return 1 }

func (a *codexAdapter) Capabilities() Capabilities {
	return Capabilities{
		NativeOSC7501: true,
		// -c mcp_servers without --ignore-user-config is pending live smoke verification.
		EphemeralMCPFlag: false,
		// Interactive TUI allows MCP in readonly; codex exec requires readOnlyHint: true annotations.
		MCPInReadonly:      MCPReadonlyYes,
		NoShellInReadonly:  false,
		ReadsAgentsMD:      true,
		IsCmdShimOnWindows: false,
		SupportsDisableSub: false,
	}
}

func (a *codexAdapter) Detect(ctx context.Context) DetectResult {
	res := DetectResult{
		ID:         a.ID(),
		Wave:       a.Wave(),
		AuthStatus: AuthUnknown,
		DoctorCmd:  "codex login status && codex doctor --json",
	}

	bin, ok := resolveBinary("codex", a.override.Binary)
	if !ok {
		res.Hint = "Install Codex CLI and run: codex login"
		return res
	}
	res.Installed = true
	res.Binary = bin
	res.Version = probeVersion(ctx, bin)

	stdout, stderr, exitCode, err := runProbe(ctx, defaultProbeTimeout, bin, "login", "status")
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
		res.Hint = "Authenticate Codex CLI with: codex login"
	default:
		res.AuthStatus = AuthUnknown
		if detail != "" {
			res.AuthDetail = detail
		} else if err != nil {
			res.AuthDetail = sanitizeDetail(err.Error())
		}
		res.Hint = "Run: codex login status"
	}

	if docOut, _, docCode, docErr := runProbe(ctx, defaultProbeTimeout, bin, "doctor", "--json"); docErr == nil && docCode == 0 {
		if summary := summarizeJSONDoctor(docOut); summary != "" {
			if res.AuthDetail != "" {
				res.AuthDetail += "; " + summary
			} else {
				res.AuthDetail = summary
			}
		}
	}
	return res
}

func (a *codexAdapter) BuildLaunch(req LaunchRequest) (LaunchSpec, error) {
	if err := validateMode(req.Mode); err != nil {
		return LaunchSpec{}, err
	}
	ov := mergeOverrides(a.override, req.Override)
	bin := effectiveBinary("codex", ov)

	extraArgs := make([]string, 0, len(ov.ExtraArgs)+len(req.ExtraArgs))
	extraArgs = append(extraArgs, ov.ExtraArgs...)
	extraArgs = append(extraArgs, req.ExtraArgs...)
	if hasFlag(extraArgs, "--remote") {
		return LaunchSpec{}, errors.New("codex --no-daemon conflicts with --remote")
	}

	argv := []string{bin, "--no-daemon"}
	if req.Mode.IsReadonly() {
		argv = append(argv, "--sandbox", "read-only", "--ask-for-approval", "on-request")
	} else {
		argv = append(argv, "--sandbox", "workspace-write")
	}

	if model := effectiveModel(req.Model, ov); model != "" {
		argv = append(argv, "-m", model)
	}
	// Never default to xhigh; only emit model_reasoning_effort when explicitly requested or overridden.
	if effort := effectiveEffort(req.Effort, ov); effort != "" {
		argv = append(argv, "-c", "model_reasoning_effort="+effort)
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

func (a *codexAdapter) SetupMCP(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(home, ".codex", "config.toml")
	block := formatTOMLMCPBlock(resolveCaliperBin(opts.BinaryPath))
	return upsertMarkedBlock(cfgPath, MarkerStart, MarkerEnd, block, opts.DryRun)
}

// SetupSkill installs skills into ~/.agents/skills/ (Codex invokes them via $caliper).
// Callers supply Codex-appropriate SKILL.md content (including $caliper wording).
func (a *codexAdapter) SetupSkill(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	return installSkills(filepath.Join(home, ".agents", "skills"), opts)
}

func (a *codexAdapter) Uninstall(_ context.Context, opts SetupOpts) error {
	home, err := resolveHome(opts.HomeDir)
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(home, ".codex", "config.toml")
	if err := removeMarkedBlock(cfgPath, MarkerStart, MarkerEnd, opts.DryRun); err != nil {
		return err
	}
	return uninstallSkills(filepath.Join(home, ".agents", "skills"), opts)
}

func summarizeJSONDoctor(raw string) string {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &parsed); err != nil {
		return ""
	}
	if okVal, exists := parsed["ok"]; exists {
		return fmt.Sprintf("doctor ok=%v", okVal)
	}
	if status, exists := parsed["status"]; exists {
		return sanitizeDetail(fmt.Sprintf("doctor status=%v", status))
	}
	return "doctor ok"
}
