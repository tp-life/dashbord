package deploystore

import (
	"github.com/tp-life/dashbord/modules/hostkit/model"
	projects "github.com/tp-life/dashbord/modules/projects"
)

// Host-domain data types live in modules/hostkit/model (shared by the host modules).

type (
	Project               = projects.Project
	EnvVar                = model.EnvVar
	DockerConfig          = model.DockerConfig
	SharedPathRule        = model.SharedPathRule
	ArtifactMapping       = model.ArtifactMapping
	Artifact              = model.Artifact
	CaddyConfig           = model.CaddyConfig
	CaddyHeader           = model.CaddyHeader
	CaddyUpstream         = model.CaddyUpstream
	CloudflareConfig      = model.CloudflareConfig
	CloudflareConfigInput = model.CloudflareConfigInput
	ComponentStatus       = model.ComponentStatus
	ConfigFile            = model.ConfigFile
	Deployment            = model.Deployment
	Host                  = model.Host
	HostComponents        = model.HostComponents
	HostInput             = model.HostInput
	InitScript            = model.InitScript
	InstalledTools        = model.InstalledTools
	Release               = model.Release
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

func DefaultLocalAppDir(slug, instSlug string) string {
	return model.DefaultLocalAppDir(slug, instSlug)
}
func ExpandLocalPath(p string) string           { return model.ExpandLocalPath(p) }
func GuessSharedPathMode(relPath string) string { return model.GuessSharedPathMode(relPath) }
func IsLocalHostID(id string) bool              { return model.IsLocalHostID(id) }
func MergeEnvVars(defaults, overrides []EnvVar) []EnvVar {
	return model.MergeEnvVars(defaults, overrides)
}
func NormalizeSharedDirs(raw []string) []string { return model.NormalizeSharedDirs(raw) }
func NormalizeSharedPaths(raw []SharedPathRule) []SharedPathRule {
	return model.NormalizeSharedPaths(raw)
}
func SanitizeIdentifier(s string) string { return model.SanitizeIdentifier(s) }

func NormalizePlatforms(raw string) string { return model.NormalizePlatforms(raw) }
