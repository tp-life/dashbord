package localsvc

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadmeIntro(t *testing.T) {
	md := "# proxyd\n\n[![ci](x.svg)](y)\n\n多节点端口映射代理工具。与 **Clash** 不同，把[每个节点](a.md)映射到端口。\n第二行。\n\n## 功能\n- a\n"
	got := readmeIntro(md)
	want := "多节点端口映射代理工具。与 Clash 不同，把每个节点映射到端口。 第二行。"
	if got != want {
		t.Fatalf("got %q", got)
	}
	if firstSentence(got) != "多节点端口映射代理工具。" {
		t.Fatalf("first sentence %q", firstSentence(got))
	}
	if readmeIntro("```\ncode\n```\n# t\n") != "" {
		t.Fatal("code-only README")
	}
}

func TestParseWhatis(t *testing.T) {
	out := "sshd (8)             - OpenSSH daemon\nsshd_config (5)      - OpenSSH daemon configuration file\nredis-server (1) - Persistent key-value database\n"
	if got := parseWhatis(out, "sshd"); got != "OpenSSH daemon" {
		t.Fatalf("got %q", got)
	}
	if got := parseWhatis("proxyd: nothing appropriate.\n", "proxyd"); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestParseColonFields(t *testing.T) {
	kv := parseColonFields("Name            : openssh\nVersion         : 10.6p2-1\nDescription     : SSH protocol implementation\nOptional Deps   : a\n                  b: c\n")
	if kv["Name"] != "openssh" || kv["Version"] != "10.6p2-1" || kv["Description"] != "SSH protocol implementation" {
		t.Fatalf("%v", kv)
	}
}

func TestKnownServiceSummary(t *testing.T) {
	for _, n := range []string{"sshd", "postgresql@16", "redis-server", "nginx", "postgres-16"} {
		if knownServiceSummary(n) == "" {
			t.Errorf("%s: no summary", n)
		}
	}
	if knownServiceSummary("proxyd") != "" {
		t.Error("unknown program must have no summary")
	}
}

func TestProgramToken(t *testing.T) {
	cases := map[string][]string{
		"python3":         {"/bin/sh", "-c", "cd /srv/app && FOO=1 python3 -m http.server"},
		"/usr/sbin/nginx": {"/usr/bin/env", "A=1", "/usr/sbin/nginx", "-g", "daemon off;"},
		"./bin/dashbord":  {"./bin/dashbord"},
		"":                {"/bin/sh", "-c", "cd /x"},
	}
	for want, argv := range cases {
		if got := programToken(argv); got != want {
			t.Errorf("%q: got %q want %q", argv, got, want)
		}
	}
}

func TestSystemdAbout(t *testing.T) {
	pa := systemdAbout(map[string]string{
		"Description": "OpenSSH Daemon", "Documentation": "man:sshd(8) https://www.openssh.com/",
		"NRestarts": "3", "Result": "exit-code", "Type": "notify", "Restart": "on-failure", "NeedDaemonReload": "yes",
		"FragmentPath": "/usr/lib/systemd/system/sshd.service",
	}, "system")
	if pa.Summary != "OpenSSH Daemon" || pa.Homepage != "https://www.openssh.com/" || len(pa.Docs) != 2 {
		t.Fatalf("%+v", pa)
	}
	text := ""
	for _, h := range pa.Health {
		text += h.Level + ":" + h.Text + "\n"
	}
	for _, want := range []string{"daemon-reload", "3 次", "非 0 退出码"} {
		if !strings.Contains(text, want) {
			t.Errorf("health missing %q:\n%s", want, text)
		}
	}
	user := ""
	for _, f := range pa.Facts {
		if f.Label == "运行用户" {
			user = f.Value
		}
	}
	if user != "root" {
		t.Errorf("system unit without User= runs as root, got %q", user)
	}
}

func TestParseJournalIssues(t *testing.T) {
	out := `{"PRIORITY":"4","MESSAGE":"deprecated option","__REALTIME_TIMESTAMP":"1795873166000000"}
{"PRIORITY":"3","MESSAGE":[98,105,110],"__REALTIME_TIMESTAMP":"1795873167000000"}
not json`
	got := parseJournalIssues([]byte(out))
	if len(got) != 2 || got[0].Level != "warn" || got[1].Level != "error" || got[1].Text != "bin" || got[0].Time == "" {
		t.Fatalf("%+v", got)
	}
}

func TestDockerAbout(t *testing.T) {
	var d map[string]any
	_ = json.Unmarshal([]byte(`{"Created":"2026-11-01T10:00:00.123Z","RestartCount":2,
	 "Config":{"Image":"docker.io/library/nginx:1.27","Labels":{"com.docker.compose.project":"web","com.docker.compose.service":"proxy","org.opencontainers.image.source":"https://github.com/nginx/docker-nginx"}},
	 "State":{"OOMKilled":true,"Health":{"Status":"unhealthy"}},
	 "HostConfig":{"RestartPolicy":{"Name":"unless-stopped"}},
	 "NetworkSettings":{"Ports":{"80/tcp":[{"HostIp":"0.0.0.0","HostPort":"8080"},{"HostIp":"::","HostPort":"8080"}],"443/tcp":null}}}`), &d)
	pa := dockerAbout(d)
	if !strings.HasPrefix(pa.Summary, "Nginx") || pa.Homepage != "https://github.com/nginx/docker-nginx" {
		t.Fatalf("%+v", pa)
	}
	facts := map[string]string{}
	for _, f := range pa.Facts {
		facts[f.Label] = f.Value
	}
	if facts["端口映射"] != ":8080 → 80/tcp" || facts["Compose 项目"] != "web / proxy" || facts["重启策略"] == "" {
		t.Fatalf("facts %v", facts)
	}
	levels := map[string]int{}
	for _, h := range pa.Health {
		levels[h.Level]++
	}
	if levels["error"] != 2 || levels["warn"] != 1 {
		t.Fatalf("health %+v", pa.Health)
	}
}

func TestInspectProjectDir(t *testing.T) {
	dir := t.TempDir()
	touchFile(t, filepath.Join(dir, "go.mod"), "module example.com/proxyd\n\ngo 1.24\n")
	touchFile(t, filepath.Join(dir, "README.md"), "# proxyd\n\n多节点端口映射代理工具。\n")
	touchFile(t, filepath.Join(dir, "bin/proxyd"), "")
	pi, desc := findProject([]string{filepath.Join(dir, "bin")})
	if pi == nil || pi.Dir != dir || pi.Name != "example.com/proxyd" || desc != "多节点端口映射代理工具。" {
		t.Fatalf("%+v %q", pi, desc)
	}
}

func TestScanIssues(t *testing.T) {
	logs := "ok line\n2026 WARN slow request\nINFO fine\npanic: boom\n==> /var/log/x.log <==\n连接失败\n"
	got := scanIssues(strings.NewReader(logs), 8)
	if len(got) != 3 || got[0].Level != "warn" || got[1].Level != "error" || got[2].Text != "连接失败" {
		t.Fatalf("%+v", got)
	}
	_ = context.Background()
}
