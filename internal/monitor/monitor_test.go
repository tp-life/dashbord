package monitor

import (
	"testing"

	"dashbord/internal/store"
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
	got := parseTools("1,0,1,1,0,1,0")
	want := store.InstalledTools{Caddy: true, Node: true, Python: true, Rsync: true}
	if got != want {
		t.Fatalf("parseTools full: got %+v want %+v", got, want)
	}
	if short := parseTools("1"); short != (store.InstalledTools{Caddy: true}) {
		t.Fatalf("parseTools short input: got %+v", short)
	}
	if none := parseTools(""); none != (store.InstalledTools{}) {
		t.Fatalf("parseTools empty: got %+v", none)
	}
}
