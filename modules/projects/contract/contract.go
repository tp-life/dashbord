// Package contract is the projects (项目) module's public protocol: capability IDs with their
// request and response types. It is a leaf package (standard library and workbench/broker only), see
// docs/plans/service-registry-architecture.md §0. `.v1` types only ever gain optional fields.
package contract

import "github.com/tp-life/workbench/broker"

// ModuleID is the projects module's ID.
const ModuleID = "projects"

// Capabilities provided by projects (projects.list.v1 / get.v1 / *_task.v1 still take JSON).
var (
	// LocalRefsV1 lists projects with their local working directory on this device (compiled
	// modules only: local paths never leave the process). ID narrows it to one project.
	LocalRefsV1 = broker.Cap[LocalRefsReq, LocalRefs]("projects.local_refs.v1")
)

// Events emitted by projects.
const (
	// EventDeleted is published after a project is deleted, locally or from a remote tombstone
	// (payload DeletedEvent): modules referencing it drop or unlink their own records.
	EventDeleted = "projects.deleted"
)

// DeletedEvent is EventDeleted's payload. FromSync is set when a remote tombstone deleted the
// project: subscribers must then not record sync changes of their own (the other device cleans
// up its copy), so sync stays loop-free.
type DeletedEvent struct {
	ProjectID string `json:"project_id"`
	FromSync  bool   `json:"from_sync,omitempty"`
}

// LocalRefsReq is LocalRefsV1's request; an empty ID lists every project (archived included).
type LocalRefsReq struct {
	ID string `json:"id,omitempty"`
}

// LocalRefs is LocalRefsV1's response; an unknown ID yields no projects.
type LocalRefs struct {
	Projects []LocalRef `json:"projects"`
}

// LocalRef is one project with its local directory ("" when it has no checkout here).
type LocalRef struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	LocalDir string `json:"local_dir"`
}
