package localsvc

import hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"

// Host-domain types shared with the deploy module (modules/hostkit/model).
type (
	EnvVar     = hostmodel.EnvVar
	Deployment = hostmodel.Deployment
	ProjectRef = hostmodel.ProjectRef
)

// MergeEnvVars merges service-level defaults with per-instance overrides (instance wins).
func MergeEnvVars(defaults, overrides []EnvVar) []EnvVar {
	return hostmodel.MergeEnvVars(defaults, overrides)
}

// DeploymentLinks lets the local services module record which supervised process backs a local
// deployment and read the project defaults it starts with. Implemented by the host's deploy store;
// nil disables the links (standalone hosts without a deploy module).
type DeploymentLinks interface {
	SetDeploymentLocalServiceID(depID, svcID string) error
	SetDeploymentAutoStart(depID string, on bool) error
	ProjectRef(projectID string) (*ProjectRef, error)
}
