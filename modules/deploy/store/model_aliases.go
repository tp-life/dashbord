package deploystore

import (
	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
	projects "github.com/tp-life/dashbord/modules/projects"
)

// Host-domain data types live in modules/hostkit/model (shared by the host modules).

type (
	Project               = projects.Project
	EnvVar                = hostmodel.EnvVar
	DockerConfig          = hostmodel.DockerConfig
	SharedPathRule        = hostmodel.SharedPathRule
	ArtifactMapping       = hostmodel.ArtifactMapping
	Artifact              = hostmodel.Artifact
	CaddyConfig           = hostmodel.CaddyConfig
	CaddyHeader           = hostmodel.CaddyHeader
	CaddyUpstream         = hostmodel.CaddyUpstream
	CloudflareConfig      = hostmodel.CloudflareConfig
	CloudflareConfigInput = hostmodel.CloudflareConfigInput
	ComponentStatus       = hostmodel.ComponentStatus
	ConfigFile            = hostmodel.ConfigFile
	Deployment            = hostmodel.Deployment
	Host                  = hostmodel.Host
	HostComponents        = hostmodel.HostComponents
	HostInput             = hostmodel.HostInput
	InitScript            = hostmodel.InitScript
	InstalledTools        = hostmodel.InstalledTools
	Release               = hostmodel.Release
)

const (
	LocalHostID = hostmodel.LocalHostID
	OSAlpine    = hostmodel.OSAlpine
	OSArch      = hostmodel.OSArch
	OSDarwin    = hostmodel.OSDarwin
	OSDebian    = hostmodel.OSDebian
	OSLinux     = hostmodel.OSLinux
	OSRHEL      = hostmodel.OSRHEL
	OSSUSE      = hostmodel.OSSUSE
)

func DefaultLocalAppDir(slug, instSlug string) string {
	return hostmodel.DefaultLocalAppDir(slug, instSlug)
}
func ExpandLocalPath(p string) string           { return hostmodel.ExpandLocalPath(p) }
func GuessSharedPathMode(relPath string) string { return hostmodel.GuessSharedPathMode(relPath) }
func IsLocalHostID(id string) bool              { return hostmodel.IsLocalHostID(id) }
func MergeEnvVars(defaults, overrides []EnvVar) []EnvVar {
	return hostmodel.MergeEnvVars(defaults, overrides)
}
func NormalizeSharedDirs(raw []string) []string { return hostmodel.NormalizeSharedDirs(raw) }
func NormalizeSharedPaths(raw []SharedPathRule) []SharedPathRule {
	return hostmodel.NormalizeSharedPaths(raw)
}
func SanitizeIdentifier(s string) string { return hostmodel.SanitizeIdentifier(s) }

func NormalizePlatforms(raw string) string { return hostmodel.NormalizePlatforms(raw) }
