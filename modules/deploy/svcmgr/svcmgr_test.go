// 部署模块独立验证生成的配置与平台行为，不接管系统服务。
package svcmgr

import (
	"os/exec"
	"strings"
	"testing"
)

// TestParseLaunchdStatus 接收 t（测试对象），验证作业状态解析。无返回值，结果不符时报告失败。
func TestParseLaunchdStatus(t *testing.T) {
	cases := []struct {
		name, out, want string
	}{
		{"missing", "__MISSING__\n", "stopped"},
		{"unloaded", "__UNLOADED__\n__RUNATLOAD__=true\n", "stopped"},
		{"running", "system/com.dashbord.api = {\n\tstate = running\n\tpid = 4242\n}\n__RUNATLOAD__=true\n", "running"},
		{"crashed", "system/com.dashbord.api = {\n\tstate = not running\n\tlast exit code = 1\n}\n__RUNATLOAD__=false\n", "failed"},
		{"exited ok", "system/com.dashbord.api = {\n\tstate = not running\n\tlast exit code = 0\n}\n", "stopped"},
	}
	for _, c := range cases {
		got, msg := parseLaunchdStatus(c.out)
		if got != c.want {
			t.Errorf("%s: status = %q (%s), want %q", c.name, got, msg, c.want)
		}
	}
}

// TestEnvFileLoaderMatchesSystemd 接收 t（测试对象），验证环境文件加载兼容性。无返回值，结果不符时报告失败。
func TestEnvFileLoaderMatchesSystemd(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	env := "# comment\n; also comment\n\n  PLAIN = value with spaces  \nDQ=\"a b\"\nSQ='c \"d\"'\nESC=\"say \\\"hi\\\" \\\\o/\"\nCRLF=x\r\nEMPTY=\nEQ=a=b\nbad-key=1\n1BAD=1\nNOEQ\nLAST=no-newline"
	script := envFileLoader + `__dashbord_load_env
for k in PLAIN DQ SQ ESC CRLF EMPTY EQ LAST; do printf '%s=[%s]\n' "$k" "${!k}"; done
env | grep -c '^bad-key=\|^1BAD=\|^NOEQ' || true
`
	cmd := exec.Command(bash, "-c", script)
	cmd.Stdin = strings.NewReader(env)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := `PLAIN=[value with spaces]
DQ=[a b]
SQ=[c "d"]
ESC=[say "hi" \o/]
CRLF=[x]
EMPTY=[]
EQ=[a=b]
LAST=[no-newline]
0
`
	if string(out) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// TestLaunchdControlScriptsParse 接收 t（测试对象），验证各操作的控制脚本语法。无返回值，结果不符时报告失败。
func TestLaunchdControlScriptsParse(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	for _, action := range []string{"start", "stop", "restart", "enable", "disable"} {
		script := launchdControlScript("api", action)
		if script == "" {
			t.Fatalf("%s: empty script", action)
		}
		if out, err := exec.Command(bash, "-n", "-c", script).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s\n%s", action, err, out, script)
		}
	}
	if s := launchdControlScript("api", "restart"); !strings.Contains(s, "bootout") || !strings.Contains(s, "bootstrap system") {
		t.Fatalf("restart must reload the plist:\n%s", s)
	}
	if s := launchdControlScript("api", "disable"); strings.Contains(s, "kickstart") {
		t.Fatalf("disable must not start the service:\n%s", s)
	}
}

// TestSystemdEvidence 接收 t（*testing.T，断言上下文），无返回值。验证运行与启用状态相互独立，
// 连接异常或截断的输出不得作为自动恢复证据。只解析文本，不访问主机。
func TestSystemdEvidence(t *testing.T) {
	for _, tc := range []struct{ out, status, unit string }{
		{"active\n|enabled", "running", "enabled"},
		{"failed\n|enabled", "failed", "enabled"},
		{"inactive\n|enabled", "stopped", "enabled"},
		{"activating\n|enabled", "unknown", "enabled"},
		{"active\n|disabled", "running", "disabled"},
		{"failed\n|masked", "failed", "disabled"},
		{"failed\n|", "failed", ""},
		{"failed", "unknown", ""},
		{"failed|enabled|disabled", "unknown", ""},
	} {
		if status, _, unit := parseSystemdStatus(tc.out, nil); status != tc.status || unit != tc.unit {
			t.Fatal(tc, status, unit)
		}
	}
	if status, _, unit := parseSystemdStatus("failed\n|enabled", exec.ErrNotFound); status != "unknown" || unit != "" {
		t.Fatal("使用连接失败时的残缺输出")
	}
}
