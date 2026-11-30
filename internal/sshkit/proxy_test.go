package sshkit

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

// TestDialFirstHopViaSOCKS5 runs a minimal SOCKS5 server on a pipe and checks the CONNECT request
// carries the target as a domain name, then that bytes flow through.
func TestDialFirstHopViaSOCKS5(t *testing.T) {
	origDial := dialRawTCP
	t.Cleanup(func() { dialRawTCP = origDial; SetProxyResolver(nil) })

	gotTarget := make(chan string, 1)
	dialRawTCP = func(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
		if addr != "127.0.0.1:7890" {
			t.Errorf("must dial the proxy, dialed %s", addr)
		}
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			buf := make([]byte, 3)
			_, _ = io.ReadFull(server, buf)
			_, _ = server.Write([]byte{5, 0})
			hdr := make([]byte, 5)
			_, _ = io.ReadFull(server, hdr) // ver cmd rsv atyp len
			name := make([]byte, int(hdr[4])+2)
			_, _ = io.ReadFull(server, name)
			gotTarget <- string(name[:len(name)-2])
			_, _ = server.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
			_, _ = server.Write([]byte("SSH-2.0-test\r\n"))
		}()
		return client, nil
	}

	if _, err := dialFirstHop(context.Background(), "vps.example.com:22", true, time.Second); err == nil {
		t.Fatal("via proxy without a resolver must fail")
	}
	SetProxyResolver(func(context.Context) (string, error) { return "127.0.0.1:7890", nil })
	conn, err := dialFirstHop(context.Background(), "vps.example.com:22", true, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if tgt := <-gotTarget; tgt != "vps.example.com" {
		t.Fatalf("target = %q", tgt)
	}
	line := make([]byte, 14)
	if _, err := io.ReadFull(conn, line); err != nil || string(line) != "SSH-2.0-test\r\n" {
		t.Fatalf("payload = %q %v", line, err)
	}
}
