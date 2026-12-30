// 自动恢复只支持有明确故障状态的远端 systemd 服务。禁止执行存量命令、重载代理或重启健康进程。
package monitor

import (
	"context"
	"path"
	"strings"
	"time"

	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	"dashbord/modules/deploy/targetguard"
	"dashbord/modules/hostkit/sshkit"
)

// RecoverSystemd 接收 ctx（限时上下文）、st（部署仓储）、h（已核准主机）、d（已绑定实例）、claim（发送前占用预算）及 probe（健康探针）。
// 返回是否复核到进程运行。连接失败、状态漂移和命令不明均返回 false，不将原始输出交给面板，也不自动重试。
func RecoverSystemd(ctx context.Context, st records.Records, h *deploymodel.Host, d *deploymodel.Deployment, claim func() bool, probe HealthProbe) (running bool) {
	client, err := sshkit.ConnectTarget(ctx, h.Connection(), 8*time.Second)
	if err != nil {
		return false
	}
	// 此连接只供此次恢复使用。取消时主动关闭，避免只读状态命令失联后长期挡住手动停服。
	// 无参回调无返回值，关闭错误不影响撤权，正常完成由下方收尾关闭。
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer func() {
		if stop() {
			_ = client.Close()
		}
	}()
	// 其他设备可能正在发布同一实例。取不到目标独占权即停止，不能消耗本地启动次数。
	ownership, err := targetguard.Acquire(ctx, client, d.ID, false)
	if err != nil {
		return false
	}
	// 无参数的收尾只释放本次所有权。无法核实释放时保持保守结果，绝不重连启动。
	defer func() {
		if ownership.Finish("") != nil {
			running = false
		}
	}()
	if !startFailedUnit(ctx, client, d, claim) {
		return false
	}
	// 启动命令成功不等于服务可用，重新采集进程和可选健康检查，结果归入当前设备的巡检缓存。
	fresh, err := sampleInstance(ctx, st, client, nil, d, time.Now().UTC(), probe)
	return err == nil && fresh != nil && fresh.RuntimeStatus == "running"
}

// startFailedUnit 接收 ctx（命令期限）、client（已认证目标）、d（实例）和 claim（最后一道本机许可检查）。
// 返回命令是否成功，读取和执行错误均拒绝后续动作。只使用固定的受管单元名和固定子命令。
func startFailedUnit(ctx context.Context, client sshkit.Target, d *deploymodel.Deployment, claim func() bool) bool {
	version := d.CurrentRelease
	if version == "" || version == "." || version == ".." || strings.ContainsAny(version, "/\\\x00\r\n") {
		return false
	}
	if !d.AutoStart || client.IsLocal() || client.Host().IsDarwin() || d.ProcessMode != "systemd" || !strings.HasPrefix(d.ServiceName, "dashbord-") || ctx.Err() != nil {
		return false
	}
	unit := sshkit.ShellQuote(d.ServiceName + ".service")
	// 禁用、屏蔽、已停止或正在由 systemd 自行重试的单元均不得拉起。远端执行时再检查一次以缩小状态变化窗口。
	guard := "test \"$(systemctl is-enabled " + unit + " 2>/dev/null)\" = enabled && test \"$(systemctl is-active " + unit + " 2>/dev/null)\" = failed"
	// 单元名可能被复用，工作目录也必须指向本次确认的发布入口。
	current := path.Join(d.EffectiveRemoteDir(), "current")
	guard += " && test \"$(systemctl show --property=WorkingDirectory --value " + unit + " 2>/dev/null)\" = " + sshkit.ShellQuote(current)
	if _, err := client.Run(guard); err != nil || inspectPointer(client, d) != "matched" || ctx.Err() != nil || !claim() {
		return false
	}
	// 最后一次许可核对可能等待读库。启动脚本必须重新验证同一目录，允许已登记的绝对链接或等价相对链接，
	// 拒绝软链形式的版本目录和临时人工切换。此时预算已经消耗，条件失效也不补发命令。
	relative := path.Join("releases", version)
	expected := sshkit.ShellQuote(path.Join(d.EffectiveRemoteDir(), relative))
	guard += " && test -d " + expected + " && test ! -L " + expected +
		" && actual=$(readlink " + sshkit.ShellQuote(current) + ") && { test \"$actual\" = " + expected +
		" || test \"$actual\" = " + sshkit.ShellQuote(relative) + "; }"
	// 领取预算时可能等待仓储。此时巡检被取消也不能把启动命令交给连接层。
	if ctx.Err() != nil {
		return false
	}
	_, err := client.RunSudoStream(ctx, guard+" && systemctl start "+unit, nil)
	return err == nil
}
