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
	// 发送前的只读核对与实际启动之间可能发生切换，必须在同一目标脚本中再次比较目录与链接。
	if !strings.Contains(cmd, "systemctl start ") || !strings.Contains(cmd, "dashbord-example.service") ||
		!strings.Contains(cmd, "test ! -L") || !strings.Contains(cmd, "readlink") || !strings.Contains(cmd, "/srv/example/releases/v1") {
		return "", errors.New("非预期指令")
	}
	if p.release != "v1" {
		return "", errors.New("模拟许可复核期间目标已切换")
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
		{true, true, "changed", 0},
	} {
		p := &unitProbe{failed: tc.failed, release: tc.release}
		// 先提供正确指向，确保这个样本可以走到许可回调。
		if tc.release == "changed" {
			p.release = "v1"
		}
		// 无参数，返回本机是否放行。故障样本在最后一次只读核对之后撤换链接。
		claim := func() bool {
			p.release = tc.release
			return tc.allowed
		}
		ok := startFailedUnit(context.Background(), p, d, claim)
		if p.starts != tc.want || ok != (tc.want == 1) {
			t.Fatal(tc, p.starts, ok)
		}
	}
}

// TestCancelDuringRecoveryClaim 接收 t（*testing.T，模拟命令断言），无返回值。
// 模拟本机许可复核正好耗尽本轮时间，连接替身即使不理会取消也不应收到启动命令。
func TestCancelDuringRecoveryClaim(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := &unitProbe{failed: true, release: "v1"}
	d := &deploymodel.Deployment{ServiceName: "dashbord-example", AutoStart: true, ProcessMode: "systemd", RemoteDir: "/srv/example", CurrentRelease: "v1"}
	// 无参数，返回已领取预算，取消上下文以模拟发送前超时，无错误。
	claim := func() bool {
		cancel()
		return true
	}
	if startFailedUnit(ctx, p, d, claim) || p.starts != 0 || ctx.Err() == nil {
		t.Fatal("超时后仍发送命令或未进入许可复核")
	}
}
