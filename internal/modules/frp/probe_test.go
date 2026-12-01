package frp

import (
	"context"
	"net"
	"strings"
	"testing"

	"dashbord/internal/store"
)

func TestProbeLocal(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	open := ln.Addr().(*net.TCPAddr).Port
	closedLn, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := closedLn.Addr().(*net.TCPAddr).Port
	closedLn.Close()
	defer ln.Close()

	m := &Module{goos: "linux"}
	res := m.probe(context.Background(), "", []probeTarget{{IP: "127.0.0.1", Port: open}, {IP: "0.0.0.0", Port: closed}})
	if !res[0].OK {
		t.Fatalf("open port reported down: %+v", res[0])
	}
	if res[1].OK || res[1].Unknown || res[1].Hint == "" {
		t.Fatalf("closed port not reported: %+v", res[1])
	}
	if h := probeHint(22, false); !strings.Contains(h, "sshd") {
		t.Fatalf("ssh hint: %q", h)
	}
}

func TestProbeable(t *testing.T) {
	cases := map[string]bool{"tcp": true, "http": true, "xtcp": true, "udp": false, "visitor": false}
	for typ, want := range cases {
		p := &store.FrpProxy{Type: typ, LocalPort: 22, Enabled: true}
		if got := probeable(p); got != want {
			t.Errorf("%s: got %v", typ, got)
		}
	}
	if probeable(&store.FrpProxy{Type: "tcp", LocalPort: 22}) {
		t.Error("disabled tunnel probed")
	}
}
