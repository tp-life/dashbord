// 实例巡检只记录可确认的事实。打开项目页不会建立连接，主动健康检查由显式操作提供。
package monitor

import (
	"context"
	"path"
	"strings"
	"time"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	"dashbord/modules/hostkit/sshkit"
)

// HealthProbe 接收上下文、已授权目标连接和实例，仅返回脱敏的健康状态码。请求失败不传递目标的错误正文。
type HealthProbe func(context.Context, sshkit.Target, *deploymodel.Deployment) string

// InspectInstance 接收 ctx（可取消上下文）、st（仓储）、ctrl（本机端口）、dep（已授权实例）及 probe（可选主动探活）。
// 返回实例或读取和保存错误。取消不计为离线；十秒连接失败只标记目标不可达，不推断进程停止。
func InspectInstance(ctx context.Context, st records.Records, ctrl LocalProcessController, dep *deploymodel.Deployment, probe HealthProbe) (*deploymodel.Deployment, error) {
	host, err := st.GetHost(dep.HostID)
	if err != nil {
		return nil, err
	}
	if host == nil || !dep.MatchesInspectionHost(host) {
		return nil, delivery.ErrTargetChanged
	}
	started := time.Now().UTC()
	client, err := sshkit.ConnectTarget(ctx, host.Connection(), 10*time.Second)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err := st.RecordInspection(*dep, delivery.Inspection{Started: started}, "无法连接部署目标"); err != nil {
			return nil, err
		}
		return st.GetDeployment(dep.ID)
	}
	defer client.Close()
	return sampleInstance(ctx, st, client, ctrl, dep, started, probe)
}

// inspectPointer 接收 client（当前连接）和 d（实例），返回版本目录匹配、漂移或空值，无异常。
// 仅读取本实例的 current 链接。直接镜像、存量服务和未确认过版本的目标没有可信目录基线，不猜测运行版本。
func inspectPointer(client sshkit.Target, d *deploymodel.Deployment) string {
	version := d.CurrentRelease
	if version == "" || version == "." || version == ".." || path.Base(version) != version || d.ProcessMode == "legacy" ||
		d.ProcessMode == "docker" && (d.DockerConfig.DeployMode == "image" || d.DockerConfig.DeployMode == "" && d.DockerConfig.Image != "") {
		return ""
	}
	dir := d.EffectiveRemoteDir()
	link := sshkit.ShellQuote(path.Join(dir, "current"))
	target, err := client.Run("test -d " + link + " && readlink " + link)
	if err != nil {
		return ""
	}
	actual := strings.TrimSpace(target)
	if !path.IsAbs(actual) {
		actual = path.Join(dir, actual)
	}
	if path.Clean(actual) == path.Join(dir, "releases", version) {
		return "matched"
	}
	return "drift"
}
