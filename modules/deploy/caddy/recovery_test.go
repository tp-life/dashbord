// 代理恢复样本只记录目标调用顺序，不执行任何提权命令或写入系统目录。
package caddy

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/hostkit/svcmgr"
)

// recoveryTarget 记录校验、重载、还原与清理的边界。未使用的目标操作由嵌入接口隔离。
type recoveryTarget struct {
	sshkit.Target
	events            []string
	drift             bool
	failRestoreReload bool
}

// Host 无参数，返回模拟 Linux 主机，无错误。不加载真实连接凭据。
func (t *recoveryTarget) Host() *model.Host { return &model.Host{} }

// WriteRemoteFileSudo 接收文件名、文本和权限（string），仅记录暂存步骤，始终返回空错误。
func (t *recoveryTarget) WriteRemoteFileSudo(string, string, string) error {
	t.events = append(t.events, "stage")
	return nil
}

// RunSudo 接收 script（目标命令），返回模拟输出或并发漂移错误。仅记录执行意图，不解释或运行脚本。
func (t *recoveryTarget) RunSudo(script string) (string, error) {
	step := "prepare"
	switch {
	case strings.Contains(script, "for part in site main"):
		step = "restore"
	case strings.Contains(script, "site.next"):
		step = "swap"
	case strings.Contains(script, "caddy validate"):
		step = "validate"
	case strings.Contains(script, "caddy reload"):
		step = "reload"
	}
	if strings.Contains(script, "rmdir") {
		step = "cleanup"
	}
	t.events = append(t.events, step)
	if step == "reload" && t.failRestoreReload && slices.Contains(t.events, "restore") {
		return "", errors.New("private")
	}
	if step == "restore" && t.drift {
		return "", errors.New("代理配置已经改变")
	}
	return "", nil
}

// TestProxyFilesOnly 接收 t（*testing.T），无返回值。旧配置重载失败时只确认文件恢复，保留原始错误和现场，不回显目标输出。
func TestProxyFilesOnly(t *testing.T) {
	target := &recoveryTarget{failRestoreReload: true}
	cause := errors.New("探活失败")
	// 无参数，返回新配置生效后的模拟探活错误。
	check := func() error { return cause }
	// 接收格式和日志参数，无返回值。只检查恢复结果，不保存代理现场路径。
	logf := func(string, ...any) {}
	err := installSite(t.Context(), target, svcmgr.CaddyEnv{Mode: "manual"}, "main", "site", "candidate", logf, check)
	if RecoveryState(err) != "files_only" || !errors.Is(err, cause) || strings.Contains(err.Error(), "private") ||
		strings.Join(target.events, " ") != "prepare stage swap validate reload restore validate reload" {
		t.Fatal(err, target.events)
	}
}

// TestProxyRecoveryAfterCheck 接收 t（*testing.T），无返回值。探活失败后须先恢复、校验、重载，现场漂移时不得继续写入。
func TestProxyRecoveryAfterCheck(t *testing.T) {
	for _, drift := range []bool{false, true} {
		target := &recoveryTarget{drift: drift}
		failed := errors.New("健康检查未通过")
		// 无参数回调模拟代理入口失败，返回原始错误以核对恢复后仍保留发布失败结论。
		check := func() error { target.events = append(target.events, "health"); return failed }
		// 日志接收格式和参数，无返回值。本样本只断言操作顺序，不持有现场路径。
		logf := func(string, ...any) {}
		err := installSite(t.Context(), target, svcmgr.CaddyEnv{Mode: "manual"}, "main", "site", "candidate", logf, check)
		want := "prepare stage swap validate reload health restore"
		if !drift {
			want += " validate reload cleanup"
		}
		state := "reloaded"
		if drift {
			state = "unverified"
		}
		if RecoveryState(err) != state || !errors.Is(err, failed) || strings.Join(target.events, " ") != want {
			t.Fatalf("恢复结果错误 %v %v", err, target.events)
		}
	}
}
