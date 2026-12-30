// 用只接受固定动作的目标替身核对启动调用次数，任何分支均不执行外部命令。
package monitor

import (
	"context"
	"errors"
	"strings"
	"testing"

	"dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

// unitProbe 只开放平台识别、只读状态、版本和受控启动，其他目标端口一旦调用即暴露测试错误。
type unitProbe struct {
	sshkit.Target
	failed  bool
	release string
	starts  int
}

// Host 无参数，返回模拟的远端 Linux 主机，不访问网络，无错误。
func (*unitProbe) Host() *model.Host { return &model.Host{ID: "remote"} }

// IsLocal 无参数，返回固定的远端标记，无错误。
func (*unitProbe) IsLocal() bool { return false }

// Run 接收 cmd（只读脚本），返回版本指向或故障确认结果。未启用和正常停止均模拟为条件失败。
func (p *unitProbe) Run(cmd string) (string, error) {
	if strings.Contains(cmd, "readlink") {
		return "releases/" + p.release, nil
	}
	if p.failed && strings.Contains(cmd, "is-enabled") && strings.Contains(cmd, "is-active") {
		return "", nil
	}
	return "", errors.New("服务未确认失败")
}

// RunSudoStream 接收上下文、脚本字符串和可空日志回调，只记录固定启动动作，错误脚本返回拒绝。
func (p *unitProbe) RunSudoStream(_ context.Context, cmd string, _ func(string)) (string, error) {
	if !strings.Contains(cmd, "systemctl start ") || !strings.Contains(cmd, "dashbord-example.service") {
		return "", errors.New("非预期指令")
	}
	p.starts++
	return "", nil
}

// TestStartFailedUnit 接收 t（测试上下文），无返回值。停止、撤权、版本漂移时只要调用一次启动就失败。
func TestStartFailedUnit(t *testing.T) {
	d := &deploymodel.Deployment{ServiceName: "dashbord-example", AutoStart: true, ProcessMode: "systemd", RemoteDir: "/srv/example", CurrentRelease: "v1"}
	for _, tc := range []struct {
		failed, allowed bool
		release         string
		want            int
	}{
		{false, true, "v1", 0}, {true, false, "v1", 0}, {true, true, "v2", 0}, {true, true, "v1", 1},
	} {
		p := &unitProbe{failed: tc.failed, release: tc.release}
		// 无参回调模拟发送前的最后许可，无错误，返回当前表项的授权结果。
		claim := func() bool { return tc.allowed }
		ok := startFailedUnit(context.Background(), p, d, claim)
		if p.starts != tc.want || ok != (tc.want == 1) {
			t.Fatal(tc, p.starts, ok)
		}
	}
}
