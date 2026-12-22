package setup

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kovarit/caliper/internal/hc"
)

type fakeDoctorHC struct {
	hc.Client
	hello hc.HelloResult
	err   error
}

func (f *fakeDoctorHC) Hello(context.Context, hc.HelloParams) (hc.HelloResult, error) {
	return f.hello, f.err
}

func (f *fakeDoctorHC) Close() error { return nil }

func writeFakeBinary(t *testing.T, dir, name, unixBody string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		p := filepath.Join(dir, name+".cmd")
		if err := os.WriteFile(p, []byte("@echo off\r\necho "+name+" 1.0.0\r\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+unixBody+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestSetupIdempotentManifestAndCleanUninstall(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	binDir := t.TempDir()

	// Install fake claude, codex, and hc binaries (deliberately omit gemini/agy to ensure .gemini is never created).
	writeFakeBinary(t, binDir, "hc", "echo hc 0.1.23")
	writeFakeBinary(t, binDir, "codex", `if [ "$1" = "login" ]; then echo "logged in"; exit 0; fi; echo "codex 1.0.0"`)
	writeFakeBinary(t, binDir, "claude", `if [ "$1" = "auth" ]; then echo '{"loggedIn":true}'; exit 0; fi; echo "claude 2.0.0"`)
	t.Setenv("PATH", binDir)

	// Pre-populate user MCP server in ~/.claude.json to verify preservation.
	claudeCfgPath := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(claudeCfgPath, []byte(`{"mcpServers":{"user_srv":{"command":"echo","args":["ok"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	opts := SetupOptions{
		HomeDir:    home,
		BinaryPath: "/usr/local/bin/caliper",
		Yes:        true,
	}

	res1, err := RunSetup(ctx, opts)
	if err != nil {
		t.Fatalf("first RunSetup failed: %v", err)
	}
	if len(res1.InstalledModFiles) == 0 {
		t.Fatal("expected Herdr App mod files to be installed")
	}
	if _, err := os.Stat(filepath.Join(res1.AppModDir, ModManifestFile)); err != nil {
		t.Fatalf("expected mod manifest %s: %v", ModManifestFile, err)
	}
	// Never create ~/.gemini when neither gemini nor agy is installed.
	if _, err := os.Stat(filepath.Join(home, ".gemini")); !os.IsNotExist(err) {
		t.Fatal(".gemini directory must not be created when gemini/agy are not installed")
	}
	// Verify Codex skill uses $caliper wording while Claude skill uses /caliper wording.
	codexSkill, err := os.ReadFile(filepath.Join(home, ".agents", "skills", "caliper", "SKILL.md"))
	if err != nil || !strings.Contains(string(codexSkill), "$caliper") {
		t.Fatalf("expected $caliper wording in ~/.agents/skills/caliper/SKILL.md: err=%v", err)
	}
	claudeSkill, err := os.ReadFile(filepath.Join(home, ".claude", "skills", "caliper", "SKILL.md"))
	if err != nil || !strings.Contains(string(claudeSkill), "/caliper") {
		t.Fatalf("expected /caliper wording in ~/.claude/skills/caliper/SKILL.md: err=%v", err)
	}

	// Idempotent re-run should write zero mod files.
	res2, err := RunSetup(ctx, opts)
	if err != nil {
		t.Fatalf("second RunSetup failed: %v", err)
	}
	if len(res2.InstalledModFiles) != 0 {
		t.Fatalf("expected idempotent re-run to install 0 mod files, got %v", res2.InstalledModFiles)
	}

	// Backup .bak created for pre-existing ~/.claude.json.
	if _, err := os.Stat(claudeCfgPath + ".bak"); err != nil {
		t.Fatalf("expected .bak backup for ~/.claude.json: %v", err)
	}

	// Edit one mod file and confirm uninstall preserves the user-modified file while removing unmodified files.
	editedModFile := filepath.Join(res1.AppModDir, "mod.json")
	if err := os.WriteFile(editedModFile, []byte(`{"custom":true}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	unOpts := opts
	unOpts.Uninstall = true
	unRes, err := RunSetup(ctx, unOpts)
	if err != nil {
		t.Fatalf("Uninstall failed: %v", err)
	}
	if _, err := os.Stat(editedModFile); err != nil {
		t.Fatalf("expected user-modified mod.json to be preserved on uninstall: %v", err)
	}
	if len(unRes.PreservedFiles) == 0 {
		t.Fatal("expected PreservedFiles to record edited mod.json")
	}
	if _, err := os.Stat(filepath.Join(res1.AppModDir, "main.js")); !os.IsNotExist(err) {
		t.Fatal("expected unmodified main.js to be removed on uninstall")
	}

	// Verify user MCP server preserved while caliper removed.
	rawClaude, err := os.ReadFile(claudeCfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]map[string]any
	if err := json.Unmarshal(rawClaude, &parsed); err != nil {
		t.Fatal(err)
	}
	if _, ok := parsed["mcpServers"]["user_srv"]; !ok {
		t.Fatal("user_srv must be preserved on uninstall")
	}
	if _, ok := parsed["mcpServers"]["caliper"]; ok {
		t.Fatal("caliper MCP entry must be removed on uninstall")
	}
}

func TestSetupPreservesCustomV2InitSkillAndCleanUninstall(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	binDir := t.TempDir()
	writeFakeBinary(t, binDir, "codex", `echo "codex 1.0.0"`)
	t.Setenv("PATH", binDir)

	// Simulate a v2 install with a customized caliper-init/SKILL.md whose hash != INIT_SKILL_SHA256.
	initDir := filepath.Join(home, ".agents", "skills", "caliper-init")
	if err := os.MkdirAll(initDir, 0o755); err != nil {
		t.Fatal(err)
	}
	customInitPath := filepath.Join(initDir, "SKILL.md")
	customBody := "# Custom User caliper-init\n"
	if err := os.WriteFile(customInitPath, []byte(customBody), 0o644); err != nil {
		t.Fatal(err)
	}
	kitDir := filepath.Join(home, ".agents", "skills", "caliper")
	if err := os.MkdirAll(kitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kitDir, ".kit-config"), []byte("INIT_SKILL_SHA256=deadbeef\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	opts := SetupOptions{HomeDir: home, BinaryPath: "caliper", Yes: true}
	res, err := RunSetup(ctx, opts)
	if err != nil {
		t.Fatalf("RunSetup failed: %v", err)
	}
	got, _ := os.ReadFile(customInitPath)
	if string(got) != customBody {
		t.Fatalf("expected custom caliper-init/SKILL.md to be preserved, got %q", string(got))
	}
	if len(res.Notes) == 0 {
		t.Fatal("expected v2 detection note")
	}

	// Uninstall must preserve custom caliper-init/SKILL.md while removing all unmodified mod files.
	opts.Uninstall = true
	if _, err := RunSetup(ctx, opts); err != nil {
		t.Fatalf("Uninstall failed: %v", err)
	}
	gotAfter, err := os.ReadFile(customInitPath)
	if err != nil || string(gotAfter) != customBody {
		t.Fatalf("expected custom caliper-init/SKILL.md to survive uninstall, err=%v got=%q", err, string(gotAfter))
	}
	if _, err := os.Stat(res.AppModDir); !os.IsNotExist(err) {
		t.Fatal("expected unmodified AppModDir to be completely removed on uninstall")
	}
}

func TestDoctorJSONWithFakePathAndMockHC(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	binDir := t.TempDir()
	writeFakeBinary(t, binDir, "hc", "echo hc 0.1.23")
	writeFakeBinary(t, binDir, "codex", `if [ "$1" = "login" ]; then echo "logged in"; exit 0; fi; echo "codex 1.0.0"`)
	t.Setenv("PATH", binDir)

	// Install mod first so doctor reports installed=true.
	if _, err := RunSetup(ctx, SetupOptions{HomeDir: home, BinaryPath: "caliper", Yes: true}); err != nil {
		t.Fatal(err)
	}

	report := RunDoctor(ctx, SetupOptions{
		HomeDir: home,
		HCDialer: func(context.Context, string) (hc.Client, error) {
			return &fakeDoctorHC{
				hello: hc.HelloResult{Version: "0.1.23", Protocol: "1.3.2", Session: "test-sess"},
			}, nil
		},
	})
	if !report.OK {
		t.Fatalf("expected doctor OK=true, got %+v", report)
	}
	if !report.HC.Connected || report.HC.Protocol != "1.3.2" {
		t.Fatalf("unexpected HC doctor status: %+v", report.HC)
	}
	if !report.Mod.Installed {
		t.Fatalf("expected mod installed=true, got %+v", report.Mod)
	}
	if len(report.Adapters) != 6 {
		t.Fatalf("expected 6 adapters in doctor report, got %d", len(report.Adapters))
	}
	table := FormatDoctorTable(report)
	if !strings.Contains(table, "connected") || !strings.Contains(table, "codex") {
		t.Fatalf("unexpected doctor table:\n%s", table)
	}
	if _, err := json.Marshal(report); err != nil {
		t.Fatalf("marshal doctor report failed: %v", err)
	}
}
