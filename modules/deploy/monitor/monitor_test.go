package monitor

import (
	"os/exec"
	"strings"
	"testing"

	deploymodel "dashbord/modules/deploy/model"
)

func TestParseKV(t *testing.T) {
	kv := parseKV("OS_INFO=Ubuntu 24.04 LTS\nARCH=x86_64\nnoise line\nTOOLS=1,0,1\n=skip\nURL=a=b\n")
	if kv["OS_INFO"] != "Ubuntu 24.04 LTS" || kv["ARCH"] != "x86_64" || kv["TOOLS"] != "1,0,1" {
		t.Fatalf("unexpected kv: %#v", kv)
	}
	if kv["URL"] != "a=b" {
		t.Fatalf("value containing '=' must be kept intact, got %q", kv["URL"])
	}
	if _, ok := kv[""]; ok {
		t.Fatalf("empty keys must be skipped")
	}
}

func TestNormalizeArch(t *testing.T) {
	cases := map[string]string{"aarch64": "arm64", "ARM64": "arm64", "x86_64": "amd64", "amd64": "amd64", "": "amd64", "riscv64": "riscv64"}
	for in, want := range cases {
		if got := normalizeArch(in); got != want {
			t.Errorf("normalizeArch(%q)=%q want %q", in, got, want)
		}
	}
}

func TestParseFloatClamps(t *testing.T) {
	cases := map[string]float64{"42.5": 42.5, " 7 ": 7, "-3": 0, "250": 100, "garbage": 0}
	for in, want := range cases {
		if got := parseFloat(in); got != want {
			t.Errorf("parseFloat(%q)=%v want %v", in, got, want)
		}
	}
}

func TestParseTools(t *testing.T) {
	got := parseTools("1,0,1,1,0,1,0,1")
	want := deploymodel.InstalledTools{Caddy: true, Node: true, Python: true, Rsync: true, Tailscale: true}
	if got != want {
		t.Fatalf("parseTools full: got %+v want %+v", got, want)
	}
	if short := parseTools("1"); short != (deploymodel.InstalledTools{Caddy: true}) {
		t.Fatalf("parseTools short input: got %+v", short)
	}
	if none := parseTools(""); none != (deploymodel.InstalledTools{}) {
		t.Fatalf("parseTools empty: got %+v", none)
	}
}

func TestParseComponentsLinuxAndDarwin(t *testing.T) {
	linuxOut := strings.Join([]string{
		"OS_INFO=Ubuntu 24.04 LTS",
		"OS_FAMILY=debian",
		"ARCH=x86_64",
		"TOOLS=1,1,0,1,0,1,0,1",
		"TS_IPS=100.64.0.10 fd7a:115c::1",
		"COMP_TAILSCALE=1|1|0|1.76.1|100.64.0.10",
		"COMP_HEADSCALE=1|1|1|0.23.0|https://hs.example.com",
		"COMP_FRPS=1|0|1|0.61.1|:7000",
		"COMP_FRPC=0|0|0||",
		"COMP_PROXYNODE=1|1|1|1.8.24|:443",
	}, "\n")

	kv, tools, comps := ParseProbeOutput(linuxOut)
	if kv["OS_FAMILY"] != "debian" || !tools.Docker || !tools.Tailscale {
		t.Fatalf("unexpected meta/tools: kv=%v tools=%+v", kv, tools)
	}
	if !comps.Tailscale.Installed || !comps.Tailscale.Running || comps.Tailscale.Summary != "100.64.0.10" || comps.Tailscale.Version != "1.76.1" {
		t.Fatalf("unexpected tailscale: %+v", comps.Tailscale)
	}
	if !comps.Headscale.Installed || !comps.Headscale.Running || !comps.Headscale.Managed || comps.Headscale.Summary != "https://hs.example.com" {
		t.Fatalf("unexpected headscale: %+v", comps.Headscale)
	}
	if !comps.Frps.Installed || comps.Frps.Running || !comps.Frps.Managed || comps.Frps.Summary != ":7000" {
		t.Fatalf("expected frps installed+stopped+managed, got %+v", comps.Frps)
	}
	if comps.Frpc.Installed || comps.Frpc.Running {
		t.Fatalf("expected frpc not installed, got %+v", comps.Frpc)
	}
	if !comps.ProxyNode.Installed || !comps.ProxyNode.Running || !comps.ProxyNode.Managed || comps.ProxyNode.Summary != ":443" {
		t.Fatalf("unexpected proxynode: %+v", comps.ProxyNode)
	}

	// macOS sample with frpc running, tailscale installed but stopped, others absent
	darwinOut := strings.Join([]string{
		"OS_INFO=macOS 15.2",
		"OS_FAMILY=darwin",
		"ARCH=arm64",
		"TOOLS=0,0,1,1,1,1,0,1",
		"TS_IPS=",
		"COMP_TAILSCALE=1|0|0|1.78.0|",
		"COMP_HEADSCALE=0|0|0||",
		"COMP_FRPS=0|0|0||",
		"COMP_FRPC=1|1|1|0.61.1|frp.example.com",
		"COMP_PROXYNODE=0|0|0||",
	}, "\n")
	_, _, dComps := ParseProbeOutput(darwinOut)
	if !dComps.Tailscale.Installed || dComps.Tailscale.Running {
		t.Fatalf("expected darwin tailscale installed+stopped, got %+v", dComps.Tailscale)
	}
	if !dComps.Frpc.Installed || !dComps.Frpc.Running || !dComps.Frpc.Managed || dComps.Frpc.Summary != "frp.example.com" {
		t.Fatalf("unexpected darwin frpc: %+v", dComps.Frpc)
	}

	// Legacy output without COMP_* lines should backfill Tailscale from TOOLS + TS_IPS
	legacyOut := "TOOLS=0,0,0,0,0,0,0,1\nTS_IPS=100.64.0.5\n"
	_, _, lComps := ParseProbeOutput(legacyOut)
	if !lComps.Tailscale.Installed || !lComps.Tailscale.Running || lComps.Tailscale.Summary != "100.64.0.5" {
		t.Fatalf("expected legacy tailscale backfill, got %+v", lComps.Tailscale)
	}
}

func TestHostProbeScriptPOSIXSyntax(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}
	cmd := exec.Command(sh, "-n")
	cmd.Stdin = strings.NewReader(hostProbeScript)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("hostProbeScript failed POSIX sh -n syntax check: %v\n%s", err, string(out))
	}
}
