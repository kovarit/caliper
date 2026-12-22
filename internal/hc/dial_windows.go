//go:build windows

package hc

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ResolveEndpoint resolves the herdr-core Windows named pipe path for session.
// Precedence: HC_SOCKET -> \\.\pipe\herdr-core-<alnum USERNAME>-<session>.sock.
func ResolveEndpoint(session string) (string, error) {
	if envSock := strings.TrimSpace(os.Getenv("HC_SOCKET")); envSock != "" {
		return envSock, nil
	}
	sess, err := normalizeSession(session)
	if err != nil {
		return "", err
	}

	rawUser := strings.TrimSpace(os.Getenv("USERNAME"))
	if rawUser == "" {
		rawUser = strings.TrimSpace(os.Getenv("USER"))
	}
	user := filterASCIIAlnum(rawUser)
	if user == "" {
		return "", errors.New("hc: USERNAME is empty and HC_SOCKET is not set")
	}

	return `\\.\pipe\herdr-core-` + user + `-` + sess + `.sock`, nil
}

func filterASCIIAlnum(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func dialEndpoint(ctx context.Context, addr string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(strings.ToLower(addr), `\\.\pipe\`) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", addr)
	}
	f, err := os.OpenFile(addr, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &pipeConn{
		f:      f,
		handle: syscall.Handle(f.Fd()),
		addr:   pipeAddr(addr),
	}, nil
}

type pipeAddr string

func (a pipeAddr) Network() string { return "pipe" }
func (a pipeAddr) String() string  { return string(a) }

// pipeConn adapts a Windows named pipe *os.File to net.Conn using pure stdlib.
type pipeConn struct {
	f         *os.File
	handle    syscall.Handle
	addr      pipeAddr
	closeOnce sync.Once
	closeErr  error
}

func (p *pipeConn) Read(b []byte) (int, error)  { return p.f.Read(b) }
func (p *pipeConn) Write(b []byte) (int, error) { return p.f.Write(b) }

func (p *pipeConn) Close() error {
	p.closeOnce.Do(func() {
		// Cancel any blocked ReadFile/WriteFile on the pipe before closing the handle.
		_ = syscall.CancelIoEx(p.handle, nil)
		p.closeErr = p.f.Close()
	})
	return p.closeErr
}

func (p *pipeConn) LocalAddr() net.Addr                { return p.addr }
func (p *pipeConn) RemoteAddr() net.Addr               { return p.addr }
func (p *pipeConn) SetDeadline(t time.Time) error      { return p.f.SetDeadline(t) }
func (p *pipeConn) SetReadDeadline(t time.Time) error  { return p.f.SetReadDeadline(t) }
func (p *pipeConn) SetWriteDeadline(t time.Time) error { return p.f.SetWriteDeadline(t) }
