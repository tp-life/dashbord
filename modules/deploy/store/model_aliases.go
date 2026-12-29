// 部署持久化层只映射本模块的实例及项目投影，主机连接数据由基础库提供。
package deploystore

import (
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	"dashbord/modules/hostkit/model"
)

type (
	// Project 是部署模块自己的只读发布配置，禁止借此端口修改项目。
	Project               = records.Project
	EnvVar                = deploymodel.EnvVar
	DockerConfig          = deploymodel.DockerConfig
	SharedPathRule        = deploymodel.SharedPathRule
	ArtifactMapping       = deploymodel.ArtifactMapping
	Artifact              = deploymodel.Artifact
	CaddyConfig           = deploymodel.CaddyConfig
	CaddyHeader           = deploymodel.CaddyHeader
	CaddyUpstream         = deploymodel.CaddyUpstream
	CloudflareConfig      = model.CloudflareConfig
	CloudflareConfigInput = model.CloudflareConfigInput
	ComponentStatus       = deploymodel.ComponentStatus
	ConfigFile            = deploymodel.ConfigFile
	Deployment            = deploymodel.Deployment
	Host                  = deploymodel.Host
	HostComponents        = deploymodel.HostComponents
	HostInput             = deploymodel.HostInput
	InitScript            = deploymodel.InitScript
	InstalledTools        = deploymodel.InstalledTools
	Release               = deploymodel.Release
)

const (
	LocalHostID = model.LocalHostID
	OSAlpine    = model.OSAlpine
	OSArch      = model.OSArch
	OSDarwin    = model.OSDarwin
	OSDebian    = model.OSDebian
	OSLinux     = model.OSLinux
	OSRHEL      = model.OSRHEL
	OSSUSE      = model.OSSUSE
)

// DefaultLocalAppDir 按 slug 和 instSlug（短名字符串）返回本机目录，无错误。
func DefaultLocalAppDir(slug, instSlug string) string {
	return deploymodel.DefaultLocalAppDir(slug, instSlug)
}

// ExpandLocalPath 按 p（路径字符串）返回家目录展开结果，无错误。
func ExpandLocalPath(p string) string { return model.ExpandLocalPath(p) }

// GuessSharedPathMode 按 relPath（路径字符串）返回建议的共享模式，无错误。
func GuessSharedPathMode(relPath string) string { return deploymodel.GuessSharedPathMode(relPath) }

// IsLocalHostID 按 id（标识字符串）返回是否为本机目标，无错误。
func IsLocalHostID(id string) bool { return model.IsLocalHostID(id) }

// MergeEnvVars 按 defaults 和 overrides（环境变量列表）返回实例覆盖后的环境，无错误。
func MergeEnvVars(defaults, overrides []EnvVar) []EnvVar {
	return deploymodel.MergeEnvVars(defaults, overrides)
}

// NormalizeSharedDirs 按 raw（目录字符串列表）返回去重目录，无错误。
func NormalizeSharedDirs(raw []string) []string { return deploymodel.NormalizeSharedDirs(raw) }

// NormalizeSharedPaths 按 raw（规则列表）返回消除嵌套后的路径规则，无错误。
func NormalizeSharedPaths(raw []SharedPathRule) []SharedPathRule {
	return deploymodel.NormalizeSharedPaths(raw)
}

// SanitizeIdentifier 按 s（原始名称）返回可用短名，无错误。
func SanitizeIdentifier(s string) string { return deploymodel.SanitizeIdentifier(s) }

// NormalizePlatforms 按 raw（平台字符串）返回标准名称，无错误。
func NormalizePlatforms(raw string) string { return model.NormalizePlatforms(raw) }
