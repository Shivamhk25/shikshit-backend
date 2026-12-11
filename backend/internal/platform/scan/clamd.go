// Package scan is the antivirus hook for uploaded files (FND-17). A Scanner reads a file and says whether it carries
// a known virus. The ClamAV adapter talks to a clamd daemon over TCP with the INSTREAM command, using only the
// standard library.
package scan

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// Scanner checks a file's bytes. It returns the name of what was found, or "" when the file is clean. An error means
// the check could not be made; callers must treat that as "not safe" and not accept the file.
type Scanner interface {
	Scan(ctx context.Context, r io.Reader) (found string, err error)
}

// ClamAV is a Scanner backed by a clamd daemon.
type ClamAV struct {
	Addr    string        // host:port of clamd
	Timeout time.Duration // whole scan, default 60 s
	Dial    func(ctx context.Context, network, addr string) (net.Conn, error)
}

const chunkSize = 64 << 10

// Scan implements Scanner.
func (c ClamAV) Scan(ctx context.Context, r io.Reader) (string, error) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dial := c.Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	conn, err := dial(ctx, "tcp", c.Addr)
	if err != nil {
		return "", fmt.Errorf("scan: connect: %w", err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if _, err := conn.Write([]byte("zINSTREAM\x00")); err != nil {
		return "", fmt.Errorf("scan: send: %w", err)
	}
	buf := make([]byte, chunkSize)
	hdr := make([]byte, 4)
	for {
		n, rerr := r.Read(buf)
		if n > 0 {
			binary.BigEndian.PutUint32(hdr, uint32(n))
			if _, err := conn.Write(append(hdr, buf[:n]...)); err != nil {
				return "", fmt.Errorf("scan: send: %w", err)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", fmt.Errorf("scan: read file: %w", rerr)
		}
	}
	if _, err := conn.Write([]byte{0, 0, 0, 0}); err != nil {
		return "", fmt.Errorf("scan: send: %w", err)
	}
	reply, err := io.ReadAll(io.LimitReader(conn, 4096))
	if err != nil {
		return "", fmt.Errorf("scan: reply: %w", err)
	}
	return parseReply(string(reply))
}

// parseReply reads clamd's answer: "stream: OK", "stream: <name> FOUND" or "... ERROR".
func parseReply(s string) (string, error) {
	s = strings.TrimSpace(strings.Trim(s, "\x00\n"))
	switch {
	case strings.HasSuffix(s, " OK"):
		return "", nil
	case strings.HasSuffix(s, " FOUND"):
		name := strings.TrimSuffix(strings.TrimPrefix(s, "stream: "), " FOUND")
		if name == "" {
			name = "unknown"
		}
		return name, nil
	}
	return "", errors.New("scan: unexpected reply: " + s)
}
