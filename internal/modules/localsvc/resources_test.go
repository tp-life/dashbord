package localsvc

import (
	"context"
	"strings"
	"testing"
)

func TestParseDarwinPS(t *testing.T) {
	out := `  630   0.4 118752 /Users/tp/work/person/proxy/bin/proxyd serve -c /Users/tp/.config/proxyd/config.yaml
  875   0.0      0 <defunct>
 1234  12.5   4096 /usr/local/bin/my app --flag "a b"
`
	got := parseDarwinPS([]byte(out))
	if len(got) != 3 {
		t.Fatalf("len=%d got=%+v", len(got), got)
	}
	p630 := got[630]
	if p630.cpu != 0.4 || p630.rss != 118752*1024 || p630.cmdline != "/Users/tp/work/person/proxy/bin/proxyd serve -c /Users/tp/.config/proxyd/config.yaml" {
		t.Fatalf("pid 630: %+v", p630)
	}
	if p875 := got[875]; p875.rss != 0 || p875.cmdline != "" {
		t.Fatalf("defunct 875: %+v", p875)
	}
	if p1234 := got[1234]; p1234.cpu != 12.5 || p1234.rss != 4096*1024 || p1234.cmdline != `/usr/local/bin/my app --flag "a b"` {
		t.Fatalf("pid 1234: %+v", p1234)
	}
}

func TestParseDarwinPSThreads(t *testing.T) {
	out := `USER   PID   TT   %CPU STAT PRI     STIME     UTIME COMMAND
root   630   ??    0.0 S    20T   0:00.05   0:00.01 /Users/   630
       630         0.0 S    20T   0:00.00   0:00.00           630
       630         0.2 S    20T   0:02.96   0:00.98           630
root   999   ??    0.0 S    20T   0:00.01   0:00.01 /sbin/x   999
`
	got := parseDarwinPSThreads([]byte(out), map[int32]bool{630: true, 875: true})
	if got[630] != 3 || got[875] != 0 || got[999] != 0 {
		t.Fatalf("threads: %+v", got)
	}
}

func TestDarwinPSStatsCombinesUsageAndThreads(t *testing.T) {
	var calls []string
	c := &collector{
		goos: "darwin",
		euid: 501,
		runPS: func(_ context.Context, args ...string) ([]byte, error) {
			calls = append(calls, strings.Join(args, " "))
			if len(args) > 0 && args[0] == "-M" {
				return []byte("USER PID TT %CPU STAT PRI STIME UTIME COMMAND\nroot 630 ?? 0.0 S 20T 0:00.05 0:00.01 /bin/proxyd 630\n 630 0.0 S 20T 0:00.00 0:00.00 630\n"), nil
			}
			return []byte("  630   0.9 118752 /Users/tp/work/person/proxy/bin/proxyd serve -c /Users/tp/.config/proxyd/config.yaml\n  875   0.0      0 <defunct>\n"), nil
		},
	}
	stats := c.darwinPSStats(context.Background(), []int32{630, 875})
	if len(calls) != 2 {
		t.Fatalf("expected 2 ps calls, got %v", calls)
	}
	st := stats[630]
	if st.cpu != 0.9 || st.rss != 118752*1024 || st.threads != 2 || st.cmdline != "/Users/tp/work/person/proxy/bin/proxyd serve -c /Users/tp/.config/proxyd/config.yaml" {
		t.Fatalf("stats[630] = %+v", st)
	}
	if z := stats[875]; z.rss != 0 || z.threads != 0 || z.cmdline != "" {
		t.Fatalf("stats[875] = %+v", z)
	}
}

func TestHostInfoCachesStaticMeta(t *testing.T) {
	c := newCollector()
	first := c.hostInfo(context.Background())
	second := c.hostInfo(context.Background())
	if first.OS == "" || first.OS != second.OS || first.Hostname != second.Hostname || first.Platform != second.Platform || first.Kernel != second.Kernel {
		t.Fatalf("static host meta mismatch: first=%+v second=%+v", first, second)
	}
}
