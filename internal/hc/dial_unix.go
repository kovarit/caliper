//go:build !windows

package hc

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ResolveEndpoint resolves the herdr-core Unix socket path for session.
// Precedence: HC_SOCKET -> $XDG_RUNTIME_DIR/herdr-core/<session>.sock ->
// /run/user/<uid>/herdr-core/<session>.sock ->
// ~/.local/state/herdr-core/<session>.sock.
func ResolveEndpoint(session string) (string, error) {
	if envSock := strings.TrimSpace(os.Getenv("HC_SOCKET")); envSock != "" {
		return envSock, nil
	}
	sess, err := normalizeSession(session)
	if err != nil {
		return "", err
	}

	sockName := sess + ".sock"
	var candidates []string
	xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR"))
	if xdg != "" {
		candidates = append(candidates, filepath.Join(xdg, "herdr-core", sockName))
	}

	runUserDir := filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
	runUserCandidate := filepath.Join(runUserDir, "herdr-core", sockName)
	candidates = append(candidates, runUserCandidate)

	var homeCandidate string
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		homeCandidate = filepath.Join(home, ".local", "state", "herdr-core", sockName)
		candidates = append(candidates, homeCandidate)
	}

	if len(candidates) == 0 {
		return "", errors.New("hc: cannot resolve Unix socket endpoint")
	}

	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}

	if xdg != "" {
		return candidates[0], nil
	}
	if info, err := os.Stat(runUserDir); err == nil && info.IsDir() {
		return runUserCandidate, nil
	}
	if homeCandidate != "" {
		return homeCandidate, nil
	}
	return candidates[0], nil
}

func dialEndpoint(ctx context.Context, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", addr)
}
