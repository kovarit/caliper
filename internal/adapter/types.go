// Package adapter defines the declarative 6-CLI adapter layer for Caliper v3.
//
// Wave 1 adapters (native OSC 7501 status): codex, claude, agy, opencode.
// Wave 2 adapters (fallback status): gemini, grok.
package adapter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Mode represents the execution permission profile requested for a CLI pane.
type Mode string

const (
	ModeReadonly Mode = "readonly"
	ModePlan     Mode = "plan"
	ModeEdit     Mode = "edit"
	ModeVerify   Mode = "verify"
)

// IsReadonly reports whether m restricts edits to read-only or plan semantics.
func (m Mode) IsReadonly() bool {
	return m == ModeReadonly || m == ModePlan
}

// Valid reports whether m is one of the four supported adapter modes.
func (m Mode) Valid() bool {
	switch m {
	case ModeReadonly, ModePlan, ModeEdit, ModeVerify:
		return true
	default:
		return false
	}
}

// Auth status values reported by DetectResult.AuthStatus.
const (
	AuthOK              = "ok"
	AuthUnauthenticated = "unauthenticated"
	AuthUnknown         = "unknown"
)

// MCPInReadonly values reported by Capabilities.MCPInReadonly.
const (
	MCPReadonlyYes               = "yes"
	MCPReadonlyReadonlyOnly      = "readonly_only"
	MCPReadonlyAllowlistRequired = "allowlist_required"
	MCPReadonlyRisky             = "risky"
	MCPReadonlyUnverified        = "unverified"
)

// MarkerStart and MarkerEnd delimit Caliper-managed TOML configuration blocks.
const (
	MarkerStart = "# caliper:start"
	MarkerEnd   = "# caliper:end"
)

const (
	defaultProbeTimeout = 4 * time.Second
	maxDetailLen        = 160
)

var secretRedactionRE = regexp.MustCompile(
	`\b(?:ghp_[A-Za-z0-9]{12,}|gho_[A-Za-z0-9]{12,}|github_pat_[A-Za-z0-9_]{12,}` +
		`|sk-[A-Za-z0-9_-]{12,}|xai-[A-Za-z0-9_-]{12,}` +
		`|AIza[0-9A-Za-z\-_]{16,}|AKIA[0-9A-Z]{12,}|Bearer\s+[A-Za-z0-9._\-]{12,})\b`,
)

// Capabilities captures verified behavioral properties of a CLI harness.
type Capabilities struct {
	NativeOSC7501      bool   `json:"native_osc7501"`
	EphemeralMCPFlag   bool   `json:"ephemeral_mcp_flag"`
	MCPInReadonly      string `json:"mcp_in_readonly"`
	NoShellInReadonly  bool   `json:"no_shell_in_readonly"`
	ReadsAgentsMD      bool   `json:"reads_agents_md"`
	IsCmdShimOnWindows bool   `json:"is_cmd_shim_on_windows"`
	SupportsDisableSub bool   `json:"supports_disable_sub"`
}

// Override represents user-supplied overrides loaded from ~/.config/caliper/adapters.toml
// or attached per launch request.
type Override struct {
	DefaultModel  string   `json:"default_model,omitempty"`
	DefaultEffort string   `json:"default_effort,omitempty"`
	ExtraArgs     []string `json:"extra_args,omitempty"`
	Binary        string   `json:"binary,omitempty"`
}

// DetectResult summarizes binary discovery, version, and non-token auth probing.
type DetectResult struct {
	ID         string `json:"id"`
	Wave       int    `json:"wave"`
	Binary     string `json:"binary,omitempty"`
	Version    string `json:"version,omitempty"`
	Installed  bool   `json:"installed"`
	AuthStatus string `json:"auth_status"`
	AuthDetail string `json:"auth_detail,omitempty"`
	DoctorCmd  string `json:"doctor_cmd,omitempty"`
	Hint       string `json:"hint,omitempty"`
}

// LaunchRequest supplies parameters for BuildLaunch.
type LaunchRequest struct {
	Mode          Mode              `json:"mode"`
	Model         string            `json:"model,omitempty"`
	Effort        string            `json:"effort,omitempty"`
	Cwd           string            `json:"cwd,omitempty"`
	Brief         string            `json:"brief,omitempty"`
	MCPConfigPath string            `json:"mcp_config_path,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	ExtraArgs     []string          `json:"extra_args,omitempty"`
	Override      *Override         `json:"override,omitempty"`
}

// LaunchSpec is the native argv, environment, and working directory passed to terminal.run.
type LaunchSpec struct {
	Argv []string          `json:"argv"`
	Env  map[string]string `json:"env,omitempty"`
	Cwd  string            `json:"cwd,omitempty"`
}

// SetupOpts configures idempotent MCP/skill installation and uninstallation.
type SetupOpts struct {
	HomeDir       string `json:"home_dir,omitempty"`
	BinaryPath    string `json:"binary_path,omitempty"`
	SkillMD       string `json:"skill_md,omitempty"`
	ReviewSkillMD string `json:"review_skill_md,omitempty"`
	InitSkillMD   string `json:"init_skill_md,omitempty"`
	DryRun        bool   `json:"dry_run,omitempty"`
}

// Adapter defines the uniform interface implemented by all 6 CLI adapters.
type Adapter interface {
	ID() string
	Wave() int
	Capabilities() Capabilities
	Detect(ctx context.Context) DetectResult
	BuildLaunch(req LaunchRequest) (LaunchSpec, error)
	SetupMCP(ctx context.Context, opts SetupOpts) error
	SetupSkill(ctx context.Context, opts SetupOpts) error
	Uninstall(ctx context.Context, opts SetupOpts) error
}

func validateMode(m Mode) error {
	if !m.Valid() {
		return fmt.Errorf("invalid adapter mode %q (want readonly, plan, edit, or verify)", m)
	}
	return nil
}

func mergeOverrides(base Override, req *Override) Override {
	out := Override{
		DefaultModel:  base.DefaultModel,
		DefaultEffort: base.DefaultEffort,
		Binary:        base.Binary,
	}
	if len(base.ExtraArgs) > 0 {
		out.ExtraArgs = append(out.ExtraArgs, base.ExtraArgs...)
	}
	if req != nil {
		if req.DefaultModel != "" {
			out.DefaultModel = req.DefaultModel
		}
		if req.DefaultEffort != "" {
			out.DefaultEffort = req.DefaultEffort
		}
		if req.Binary != "" {
			out.Binary = req.Binary
		}
		if len(req.ExtraArgs) > 0 {
			out.ExtraArgs = append(out.ExtraArgs, req.ExtraArgs...)
		}
	}
	return out
}

func effectiveBinary(defaultName string, ov Override) string {
	if strings.TrimSpace(ov.Binary) != "" {
		return ov.Binary
	}
	return defaultName
}

func effectiveModel(reqModel string, ov Override) string {
	if strings.TrimSpace(reqModel) != "" {
		return strings.TrimSpace(reqModel)
	}
	return strings.TrimSpace(ov.DefaultModel)
}

func effectiveEffort(reqEffort string, ov Override) string {
	if strings.TrimSpace(reqEffort) != "" {
		return strings.TrimSpace(reqEffort)
	}
	return strings.TrimSpace(ov.DefaultEffort)
}

func cloneEnv(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func hasFlag(args []string, flag string) bool {
	prefix := flag + "="
	for _, a := range args {
		if a == flag || strings.HasPrefix(a, prefix) {
			return true
		}
	}
	return false
}

func containsUnsafeCmdChars(s string) bool {
	return strings.ContainsAny(s, "\r\n\x00")
}

func isWindowsCmdShimPath(bin string) bool {
	ext := strings.ToLower(filepath.Ext(bin))
	return ext == ".cmd" || ext == ".bat"
}

func resolveHome(homeDir string) (string, error) {
	if strings.TrimSpace(homeDir) != "" {
		return homeDir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return home, nil
}

func resolveCaliperBin(binaryPath string) string {
	if strings.TrimSpace(binaryPath) != "" {
		return binaryPath
	}
	return "caliper"
}

func resolveBinary(defaultName, overrideBin string) (string, bool) {
	candidate := effectiveBinary(defaultName, Override{Binary: overrideBin})
	if strings.ContainsAny(candidate, `/\`) {
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			return "", false
		}
		abs, err := filepath.Abs(candidate)
		if err != nil {
			return candidate, true
		}
		return abs, true
	}
	p, err := exec.LookPath(candidate)
	if err != nil {
		return "", false
	}
	return p, true
}

func runProbe(ctx context.Context, timeout time.Duration, binary string, args ...string) (stdout, stderr string, exitCode int, err error) {
	if timeout <= 0 {
		timeout = defaultProbeTimeout
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, binary, args...)
	var outBuf, errBuf limitedBuffer
	outBuf.limit = 32 * 1024
	errBuf.limit = 16 * 1024
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf

	runErr := cmd.Run()
	stdout = outBuf.String()
	stderr = errBuf.String()
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			return stdout, stderr, exitErr.ExitCode(), runErr
		}
		return stdout, stderr, -1, runErr
	}
	return stdout, stderr, 0, nil
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	if b.limit > 0 && b.buf.Len() < b.limit {
		rem := b.limit - b.buf.Len()
		if len(p) > rem {
			p = p[:rem]
		}
		_, _ = b.buf.Write(p)
	}
	return origLen, nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(strings.TrimRight(line, "\r"))
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func sanitizeDetail(s string) string {
	line := firstNonEmptyLine(s)
	if line == "" {
		return ""
	}
	redacted := secretRedactionRE.ReplaceAllString(line, "[REDACTED]")
	if len(redacted) > maxDetailLen {
		return redacted[:maxDetailLen-3] + "..."
	}
	return redacted
}

func probeVersion(ctx context.Context, binary string) string {
	stdout, stderr, _, err := runProbe(ctx, 3*time.Second, binary, "--version")
	if err != nil && stdout == "" && stderr == "" {
		return ""
	}
	if line := sanitizeDetail(stdout); line != "" {
		return line
	}
	return sanitizeDetail(stderr)
}

func formatTOMLMCPBlock(caliperBin string) string {
	return fmt.Sprintf("[mcp_servers.caliper]\ncommand = %s\nargs = [\"mcp\"]\n", quoteTOMLBasicString(caliperBin))
}

func skillEntries(opts SetupOpts) []struct {
	name    string
	content string
} {
	return []struct {
		name    string
		content string
	}{
		{name: "caliper", content: opts.SkillMD},
		{name: "caliper-review", content: opts.ReviewSkillMD},
		{name: "caliper-init", content: opts.InitSkillMD},
	}
}

func installSkills(skillsRoot string, opts SetupOpts) error {
	for _, entry := range skillEntries(opts) {
		if entry.content == "" {
			continue
		}
		target := filepath.Join(skillsRoot, entry.name, "SKILL.md")
		if opts.DryRun {
			continue
		}
		if err := WriteSkillFile(target, entry.content); err != nil {
			return err
		}
	}
	return nil
}

func uninstallSkills(skillsRoot string, opts SetupOpts) error {
	for _, entry := range skillEntries(opts) {
		dir := filepath.Join(skillsRoot, entry.name)
		target := filepath.Join(dir, "SKILL.md")
		if opts.DryRun {
			continue
		}
		if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove skill %s: %w", target, err)
		}
		// Only removes the directory if it is now empty; preserves user files.
		if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
			// Ignore non-empty directory errors.
			continue
		}
	}
	return nil
}

func buildStdioMCPEntry(caliperBin string, includeType bool) map[string]any {
	entry := map[string]any{
		"command": caliperBin,
		"args":    []any{"mcp"},
	}
	if includeType {
		entry["type"] = "stdio"
	}
	return entry
}
