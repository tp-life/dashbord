// 发布配置是部署拥有的本机执行证据。只保存该次使用的配置与必要的目标身份，不持有主机连接凭据和项目构建脚本。
package records

import (
	"path"
	"reflect"
	"strings"
	"time"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
)

// ReleaseConfiguration 仅在执行器、加密仓储及对照用例内传递，不能直接作为接口响应。
// 项目默认值只用于还原当时的合并结果，不得逆向写入项目或转为实例覆盖值。
type ReleaseConfiguration struct {
	ReleaseID, DeploymentID, ProjectID, HostID, Directory, EnvironmentID string
	Defaults, Overrides                                                  []deploymodel.EnvVar
	Files                                                                []deploymodel.ConfigFile
	DefaultPaths, Paths                                                  []deploymodel.SharedPathRule
	Dirs                                                                 []string
	CaddyEnabled                                                         bool
	Caddy                                                                deploymodel.CaddyConfig
	Docker                                                               deploymodel.DockerConfig
	ProcessMode, ServiceName, ExecStart, RunUser                         string
	AutoStart                                                            bool
	HealthType, HealthTarget                                             string
	HealthTimeout                                                        int
}

// ConfigurationVersion 是本机执行回执的只读索引，无配置内容。没有快照的旧回执不能用于复制。
type ConfigurationVersion struct {
	ID        string    `json:"id"`
	Version   string    `json:"version"`
	Action    string    `json:"action"`
	AppliedAt time.Time `json:"applied_at"`
	Available bool      `json:"available"`
}

// CaptureConfiguration 接收 releaseID（回执键，草稿为空）、d（已解析实例）和 p（授权项目投影），返回只读配置，无错误。
// 调用后立即加密或比较，不跨任务持有底层切片。运行状态、服务绑定、连接密钥和临时参数不属于可复制的草稿。
func CaptureConfiguration(releaseID string, d *deploymodel.Deployment, p *Project) ReleaseConfiguration {
	return ReleaseConfiguration{
		ReleaseID: releaseID, DeploymentID: d.ID, ProjectID: d.ProjectID, HostID: d.HostID, Directory: d.EffectiveRemoteDir(), EnvironmentID: d.EnvironmentID,
		Defaults: p.DefaultEnvVars, Overrides: d.EnvVars, Files: d.ConfigFiles, DefaultPaths: p.SharedPaths, Paths: d.SharedPaths, Dirs: d.SharedDirs,
		CaddyEnabled: d.CaddyEnabled, Caddy: d.CaddyConfig, Docker: d.DockerConfig,
		ProcessMode: d.ProcessMode, ServiceName: d.ServiceName, ExecStart: d.ExecStart, RunUser: d.RunUser, AutoStart: d.AutoStart,
		HealthType: d.HealthCheckType, HealthTarget: d.HealthCheckTarget, HealthTimeout: d.HealthCheckTimeout,
	}
}

// Matches 接收 d（当前实例），返回是否仍为原项目、主机、目录和环境，无错误。禁止把历史秘密跨目标复制或比较。
func (c ReleaseConfiguration) Matches(d *deploymodel.Deployment) bool {
	return d != nil && c.DeploymentID == d.ID && c.ProjectID == d.ProjectID && c.HostID == d.HostID && c.Directory == d.EffectiveRemoteDir() && c.EnvironmentID == d.EnvironmentID
}

// variables 接收 entries（变量列表），返回与发布合并顺序相同的键值集合，无错误。覆盖以最后一次声明为准。
func variables(entries []deploymodel.EnvVar) map[string]string {
	out := make(map[string]string, len(entries))
	for _, kv := range deploymodel.MergeEnvVars(nil, entries) {
		out[kv.Key] = kv.Value
	}
	return out
}

// files 接收 entries（内联文件），返回以实际落盘相对路径为键的对照集合，无错误。空路径按写入器规则跳过。
func files(entries []deploymodel.ConfigFile) map[string]string {
	out := make(map[string]string, len(entries))
	for _, file := range entries {
		name := strings.TrimPrefix(path.Clean("/"+strings.TrimSpace(file.Path)), "/")
		if name != "" && name != "." {
			out[name] = file.Content
		}
	}
	return out
}

// ConfigurationChanges 接收 before、after（本机历史或草稿），返回可展示的差异。结构化配置只公开分组变化，无错误。
func ConfigurationChanges(before, after ReleaseConfiguration) []delivery.Change {
	changes := delivery.CompareEntries("项目默认变量", variables(before.Defaults), variables(after.Defaults), true)
	changes = append(changes, delivery.CompareEntries("实例变量", variables(before.Overrides), variables(after.Overrides), true)...)
	changes = append(changes, delivery.CompareEntries("合并变量", variables(deploymodel.MergeEnvVars(before.Defaults, before.Overrides)), variables(deploymodel.MergeEnvVars(after.Defaults, after.Overrides)), true)...)
	changes = append(changes, delivery.CompareEntries("内联文件", files(before.Files), files(after.Files), false)...)
	// 同一分组内不展开命令、密钥、头部、健康地址或路径，避免按字段差异泄露敏感内容。
	groups := []struct {
		name    string
		changed bool
	}{
		{"共享路径", !reflect.DeepEqual(before.DefaultPaths, after.DefaultPaths) || !reflect.DeepEqual(before.Paths, after.Paths) || !reflect.DeepEqual(before.Dirs, after.Dirs)},
		{"代理配置", before.CaddyEnabled != after.CaddyEnabled || !reflect.DeepEqual(before.Caddy, after.Caddy)},
		{"容器配置", !reflect.DeepEqual(before.Docker, after.Docker)},
		{"进程配置", before.ProcessMode != after.ProcessMode || before.ServiceName != after.ServiceName || before.ExecStart != after.ExecStart || before.RunUser != after.RunUser || before.AutoStart != after.AutoStart},
		{"健康检查", before.HealthType != after.HealthType || before.HealthTarget != after.HealthTarget || before.HealthTimeout != after.HealthTimeout},
	}
	for _, g := range groups {
		if g.changed {
			changes = append(changes, delivery.Change{Group: g.name, Kind: "变更"})
		}
	}
	return changes
}

// OverrideChanges 无参数，返回当前实例相对于项目默认值的实际变量差异，无错误。相同值的重复覆盖不列为变更。
func (c ReleaseConfiguration) OverrideChanges() []delivery.Change {
	return delivery.CompareEntries("实例覆盖", variables(c.Defaults), variables(deploymodel.MergeEnvVars(c.Defaults, c.Overrides)), true)
}

// HasDraftChanges 接收 draft（当前草稿），返回可复制部分是否有实际变化，无错误。项目模板、运行命令和代理不参与复制。
func (c ReleaseConfiguration) HasDraftChanges(draft ReleaseConfiguration) bool {
	return !reflect.DeepEqual(variables(c.Overrides), variables(draft.Overrides)) || !reflect.DeepEqual(files(c.Files), files(draft.Files))
}
