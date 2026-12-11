package scan_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/scan"
)

// fakeClamd answers one INSTREAM request and returns the bytes it received.
func fakeClamd(t *testing.T, reply string) (addr string, got <-chan []byte) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	ch := make(chan []byte, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		cmd := make([]byte, len("zINSTREAM\x00"))
		if _, err := io.ReadFull(c, cmd); err != nil || string(cmd) != "zINSTREAM\x00" {
			ch <- nil
			return
		}
		var body bytes.Buffer
		for {
			var n uint32
			if err := binary.Read(c, binary.BigEndian, &n); err != nil {
				ch <- nil
				return
			}
			if n == 0 {
				break
			}
			if _, err := io.CopyN(&body, c, int64(n)); err != nil {
				ch <- nil
				return
			}
		}
		_, _ = c.Write([]byte(reply + "\x00"))
		ch <- body.Bytes()
	}()
	return l.Addr().String(), ch
}

func TestCleanFileIsStreamedAndPasses(t *testing.T) {
	addr, got := fakeClamd(t, "stream: OK")
	data := bytes.Repeat([]byte("a"), 150_000) // more than two chunks
	found, err := scan.ClamAV{Addr: addr}.Scan(context.Background(), bytes.NewReader(data))
	if err != nil || found != "" {
		t.Fatalf("found=%q err=%v", found, err)
	}
	if !bytes.Equal(<-got, data) {
		t.Error("clamd did not receive the whole file")
	}
}

func TestInfectedFileIsNamed(t *testing.T) {
	addr, _ := fakeClamd(t, "stream: Eicar-Test-Signature FOUND")
	found, err := scan.ClamAV{Addr: addr}.Scan(context.Background(), strings.NewReader("x"))
	if err != nil || found != "Eicar-Test-Signature" {
		t.Fatalf("found=%q err=%v", found, err)
	}
}

func TestDaemonErrorsAndOutagesAreErrorsNotCleanResults(t *testing.T) {
	addr, _ := fakeClamd(t, "INSTREAM size limit exceeded. ERROR")
	if found, err := (scan.ClamAV{Addr: addr}).Scan(context.Background(), strings.NewReader("x")); err == nil || found != "" {
		t.Errorf("clamd error: found=%q err=%v", found, err)
	}
	if _, err := (scan.ClamAV{Addr: "127.0.0.1:1"}).Scan(context.Background(), strings.NewReader("x")); err == nil {
		t.Error("an unreachable daemon must be an error")
	}
}
