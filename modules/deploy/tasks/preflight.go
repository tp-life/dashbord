// 交付预检仅使用部署所有者的本机证据。预览与确认分别读取，不能用历史巡检记录承诺当前可达或端口可用。
package tasks

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
)

// inspectTarget 接收 d（实例）、p（项目投影）、h（主机）、action 与 version（操作和回退目录），返回脱敏目标或硬错误。
// 全程只读，不持有多个查询间的事务。确认和真正交付时再次核对目标摘要，避免以预览时的状态授权后续变更。
func (m *DeployManager) inspectTarget(d *deploymodel.Deployment, p *records.Project, h *deploymodel.Host, action, version string) (ReviewTarget, error) {
	target := ReviewTarget{ID: d.ID, Instance: d.InstanceName, HostID: h.ID, Host: h.Name, Account: h.Username, Platform: h.TargetPlatform(), Environment: d.EnvironmentName, Risk: d.EnvironmentRisk, Current: d.CurrentRelease, Directory: d.EffectiveRemoteDir()}
	if d.EnvironmentID == "" {
		target.Environment = "未分配"
	} else if target.Environment == "" {
		target.Environment = "环境待核对"
	}
	if err := deployer.CheckHealthTarget(d); err != nil {
		return target, err
	}
	if h.KeyFileMissing {
		return target, errors.New("本机缺少所选主机的密钥文件，请修复后再预览")
	}
	fresh := false
	if h.LastCheckedAt != nil {
		age := time.Since(*h.LastCheckedAt)
		fresh = age >= 0 && age <= 5*time.Minute
	}
	evidence := delivery.Evidence{Risk: d.EnvironmentRisk, HasVersion: d.CurrentRelease != "", HealthConfigured: deployer.CanObserve(d), Fresh: fresh, Online: h.Status == "online", DiskPercent: h.DiskUsage, NeedsDocker: d.ProcessMode == "docker", NeedsCaddy: d.CaddyEnabled, Docker: h.InstalledTools.Docker, Caddy: h.InstalledTools.Caddy}
	findings, err := evidence.Findings()
	if err != nil {
		return target, err
	}
	target.Findings = findings
	target.Commit, err = m.store.ReleaseCommit(d.ID, d.CurrentRelease)
	if err != nil {
		return target, errors.New("无法核对当前版本来源")
	}
	if action == "rollback" {
		target.Destination, err = m.store.ReleaseCommit(d.ID, version)
		if err != nil {
			return target, errors.New("无法核对回滚版本来源")
		}
	} else if action == "config_sync" {
		target.Destination = target.Commit
	}
	// 只公开数量、进程模式和依赖，不在响应中携带环境变量键值、端口映射、配置文件正文或原始探测地址。
	// 逐项按键核对默认值和覆盖值。键名及值均不出本机，仅展示新增与实际变更数。
	defaults := make(map[string]string, len(p.DefaultEnvVars))
	for _, entry := range p.DefaultEnvVars {
		defaults[entry.Key] = entry.Value
	}
	var added, changed int
	for _, entry := range d.EnvVars {
		if previous, ok := defaults[entry.Key]; !ok {
			added++
		} else if previous != entry.Value {
			changed++
		}
	}
	target.Configuration = fmt.Sprintf("相对项目默认变量新增 %d 项，覆盖变更 %d 项，配置文件 %d 份，共享路径规则 %d 条", added, changed, len(d.ConfigFiles), len(d.SharedPaths)+len(p.SharedPaths))
	// 回滚只切换代码。发布与配置同步才会应用草稿，历史缺失时保留未知状态，不能把空列表解释为没有变化。
	if action != "rollback" {
		summary := "无可对照的本机成功配置"
		if versions, readErr := m.store.ConfigurationVersions(d.ID, 0, 1); readErr == nil && len(versions) > 0 && versions[0].Available {
			if previous, loadErr := m.store.ReadConfiguration(d.ID, versions[0].ID); loadErr == nil && previous.Matches(d) {
				changes := records.ConfigurationChanges(previous, records.CaptureConfiguration("", d, p))
				summary = fmt.Sprintf("与本机最近成功配置相比有 %d 条差异", len(changes))
			}
		}
		target.Configuration += " · " + summary
	}
	target.Dependencies = d.ProcessMode
	if d.CaddyEnabled {
		target.Dependencies += " + Caddy"
	}
	if len(d.DockerConfig.Ports) > 0 {
		target.Dependencies += fmt.Sprintf(" · 端口映射 %d 项", len(d.DockerConfig.Ports))
	}
	return target, nil
}

// sealPreflight 接收 view（尚未签发的预览）及 req（本次操作）和 build（bool，是否现场打包），返回预检摘要或序列化错误。
// 告警依据与页面同源，确认请求不可将其删除。生成摘要时排除之后才签发的令牌和过期时间。
func sealPreflight(view *DeliveryReview, req DeployTaskRequest, build bool) ([sha256.Size]byte, error) {
	view.Device, _ = os.Hostname()
	if view.Device == "" {
		view.Device = "当前执行设备（名称未知）"
	}
	// 单次运行成功只说明指定提交的该项检查通过。平台未提供同摘要产物时，仍须核对本机包的真实来源。
	warning := "未实时核实端口占用、服务依赖、目标目录容量及 CI 结果，请在执行前核对"
	if view.CI != nil {
		warning = "请核实端口占用、服务依赖、目标目录容量以及其他必需检查"
	}
	view.Findings = []delivery.Finding{
		{Level: "warning", Message: warning},
		{Level: "info", Message: "代码回退不能恢复数据库和共享文件，请另外保留恢复方案"},
	}
	if view.CI != nil && !view.CI.Matched {
		view.Findings = append(view.Findings, delivery.Finding{Level: "warning", Message: "仅核实指定运行与归档登记的提交相同，未证实包内容一致，请核对构建来源"})
	}
	if build {
		view.Findings = append(view.Findings, delivery.Finding{Level: "warning", Message: "打包前无法确定最终内容摘要，提交标识不覆盖未提交文件"})
	}
	if len(req.OverrideConfigs)+len(req.ReinitPaths) > 0 {
		view.Findings = append(view.Findings, delivery.Finding{Level: "warning", Message: "本次可能覆盖共享配置或重新初始化路径，请核实备份"})
	}
	raw, err := json.Marshal(view)
	if err != nil {
		return [sha256.Size]byte{}, errors.New("无法生成预检摘要")
	}
	return sha256.Sum256(raw), nil
}
