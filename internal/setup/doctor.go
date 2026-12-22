package setup

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kovarit/caliper"
	"github.com/kovarit/caliper/internal/adapter"
	"github.com/kovarit/caliper/internal/hc"
)

// HCDoctorStatus describes herdr-core availability and OpenRPC connectivity.
type HCDoctorStatus struct {
	Installed bool   `json:"installed"`
	Binary    string `json:"binary,omitempty"`
	Connected bool   `json:"connected"`
	Session   string `json:"session"`
	Version   string `json:"version,omitempty"`
	Protocol  string `json:"protocol,omitempty"`
	Error     string `json:"error,omitempty"`
	Hint      string `json:"hint,omitempty"`
}

// ModDoctorStatus describes the installed state of the Herdr App caliper-swarm mod.
type ModDoctorStatus struct {
	Dir       string   `json:"dir"`
	Installed bool     `json:"installed"`
	Manifest  bool     `json:"manifest"`
	Files     int      `json:"files"`
	Modified  []string `json:"modified,omitempty"`
	Missing   []string `json:"missing,omitempty"`
	Hint      string   `json:"hint,omitempty"`
}

// DoctorReport aggregates zero-token environment health checks for Caliper v3.
type DoctorReport struct {
	Version  string                 `json:"version"`
	HC       HCDoctorStatus         `json:"hc"`
	Mod      ModDoctorStatus        `json:"mod"`
	Adapters []adapter.DetectResult `json:"adapters"`
	OK       bool                   `json:"ok"`
}

// RunDoctor checks hc binary and OpenRPC hello handshake, Herdr App mod state,
// and all 6 registered CLI adapters without consuming LLM tokens.
func RunDoctor(ctx context.Context, opts SetupOptions) DoctorReport {
	report := DoctorReport{
		Version: caliper.Version(),
	}
	paths, err := resolveSetupPaths(opts)
	if err != nil {
		report.HC.Error = err.Error()
		report.HC.Hint = "Ensure HOME or --home is set."
		return report
	}

	report.HC = probeHC(ctx, opts, paths.hcSession)
	report.Mod = checkModStatus(paths.appModDir)

	reg := resolveRegistry(opts, paths)
	report.Adapters = reg.DetectAll(ctx)

	installedAdapters := 0
	for _, a := range report.Adapters {
		if a.Installed {
			installedAdapters++
		}
	}
	report.OK = report.HC.Connected && installedAdapters > 0
	return report
}

func probeHC(ctx context.Context, opts SetupOptions, session string) HCDoctorStatus {
	status := HCDoctorStatus{
		Session: session,
	}
	if bin, err := exec.LookPath("hc"); err == nil {
		status.Installed = true
		status.Binary = bin
	}

	dialCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var client hc.Client
	var dialErr error
	if opts.HCDialer != nil {
		client, dialErr = opts.HCDialer(dialCtx, session)
	} else if status.Installed {
		client, dialErr = hc.NewSocketClient(dialCtx, session)
	} else {
		status.Hint = "Install herdr-core (hc) and start a session."
		return status
	}
	if dialErr != nil {
		status.Error = dialErr.Error()
		if status.Installed {
			status.Hint = "Start herdr-core daemon or verify HC_SOCKET / --session."
		} else {
			status.Hint = "Install herdr-core (hc) and start a session."
		}
		return status
	}
	defer func() { _ = client.Close() }()

	hello, err := client.Hello(dialCtx, hc.HelloParams{
		Client:  "caliper",
		Version: caliper.Version(),
	})
	if err != nil {
		status.Error = err.Error()
		status.Hint = "Verify herdr-core OpenRPC compatibility with: hc status"
		return status
	}
	status.Connected = true
	status.Version = hello.Version
	status.Protocol = hello.Protocol
	if hello.Session != "" {
		status.Session = hello.Session
	}
	return status
}

func checkModStatus(appModDir string) ModDoctorStatus {
	st := ModDoctorStatus{
		Dir: appModDir,
	}
	manifest, err := readManifest(filepath.Join(appModDir, ModManifestFile))
	if err == nil {
		st.Manifest = true
	}

	modFS, fsErr := caliper.HerdrModFS()
	if fsErr != nil {
		st.Hint = "Run: caliper setup"
		return st
	}

	var expected []string
	_ = fs.WalkDir(modFS, ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr == nil && !d.IsDir() {
			expected = append(expected, rel)
		}
		return nil
	})
	sort.Strings(expected)

	for _, rel := range expected {
		dst := filepath.Join(appModDir, filepath.FromSlash(rel))
		data, readErr := os.ReadFile(dst)
		if readErr != nil {
			st.Missing = append(st.Missing, rel)
			continue
		}
		st.Files++
		if st.Manifest {
			if want, ok := manifest[rel]; ok && sha256Hex(data) != want {
				st.Modified = append(st.Modified, rel)
			}
		}
	}

	st.Installed = len(expected) > 0 && len(st.Missing) == 0
	if !st.Installed {
		st.Hint = "Run: caliper setup"
	} else if len(st.Modified) > 0 {
		st.Hint = "Local edits detected in Herdr App mod; reinstall with caliper setup if unintended."
	}
	return st
}

// FormatDoctorTable renders DoctorReport as a compact human-readable table with
// single-line fix hints.
func FormatDoctorTable(r DoctorReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Caliper %s Doctor\n\n", r.Version)

	hcState := "missing"
	if r.HC.Connected {
		hcState = "connected"
	} else if r.HC.Installed {
		hcState = "unreachable"
	}
	hcDetail := r.HC.Version
	if r.HC.Protocol != "" {
		if hcDetail != "" {
			hcDetail += " "
		}
		hcDetail += "(protocol " + r.HC.Protocol + ")"
	}
	if !r.HC.Connected && r.HC.Error != "" {
		hcDetail = r.HC.Error
	}
	fmt.Fprintf(&b, "%-12s %-12s %s\n", "COMPONENT", "STATUS", "DETAIL")
	fmt.Fprintf(&b, "%-12s %-12s %s\n", "hc", hcState, strings.TrimSpace(hcDetail))
	if r.HC.Hint != "" {
		fmt.Fprintf(&b, "  hint: %s\n", r.HC.Hint)
	}

	modState := "missing"
	modDetail := r.Mod.Dir
	if r.Mod.Installed {
		modState = "installed"
		if len(r.Mod.Modified) > 0 {
			modState = "modified"
		}
		modDetail = fmt.Sprintf("%d file(s) at %s", r.Mod.Files, r.Mod.Dir)
	} else if r.Mod.Files > 0 {
		modState = "partial"
		modDetail = fmt.Sprintf("%d missing at %s", len(r.Mod.Missing), r.Mod.Dir)
	}
	fmt.Fprintf(&b, "%-12s %-12s %s\n", "herdr-mod", modState, modDetail)
	if r.Mod.Hint != "" {
		fmt.Fprintf(&b, "  hint: %s\n", r.Mod.Hint)
	}

	fmt.Fprintf(&b, "\n%-12s %-5s %-10s %-16s %s\n", "CLI", "WAVE", "INSTALLED", "AUTH", "DETAIL")
	for _, a := range r.Adapters {
		inst := "no"
		if a.Installed {
			inst = "yes"
		}
		detail := a.Version
		if a.AuthDetail != "" {
			if detail != "" {
				detail += " | "
			}
			detail += a.AuthDetail
		}
		fmt.Fprintf(&b, "%-12s %-5d %-10s %-16s %s\n", a.ID, a.Wave, inst, a.AuthStatus, detail)
		if a.Hint != "" && (!a.Installed || a.AuthStatus != adapter.AuthOK) {
			fmt.Fprintf(&b, "  hint: %s\n", a.Hint)
		}
	}
	return b.String()
}
