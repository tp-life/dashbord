// Package contract is 本机服务 (localsvc)'s public capability contract: IDs, constants and
// request/response shapes only.
package contract

import "github.com/tp-life/workbench/broker"

// ModuleID is the provider module's ID.
const ModuleID = "local"

// Service kinds addressed by ServiceRef.Kind.
const (
	KindSystemd = "systemd"
	KindLaunchd = "launchd"
	KindBrew    = "brew"
	KindDocker  = "docker"
)

// Normalised runtime states (RefStatus.State).
const (
	StateRunning  = "running"
	StateStopped  = "stopped"
	StateFailed   = "failed"
	StateStarting = "starting"
	StateStopping = "stopping"
	StateNotFound = "not-found"
	StateUnknown  = "unknown"
)

// RefStatusV1 reports the state of a service addressed by kind / scope / ref, whether or not it
// is in the local services list (compiled_only).
var RefStatusV1 = broker.Cap[ServiceRef, RefStatus]("local.ref_status.v1")

// ControlRefV1 starts, stops or restarts a service addressed by kind / scope / ref (compiled_only;
// callers restrict the ServiceRef to services they own, e.g. frp's own frpc unit).
var ControlRefV1 = broker.Cap[ControlReq, RefStatus]("local.control_ref.v1")

// RegisterV1 adds a service to the local services list unless one with the same kind / scope / ref
// is already listed (compiled_only; idempotent).
var RegisterV1 = broker.Cap[Registration, RegisterRes]("local.register.v1")

// UnregisterV1 removes the listed services with the given kind / scope / ref (compiled_only).
var UnregisterV1 = broker.Cap[ServiceRef, UnregisterRes]("local.unregister.v1")

// ServiceRef addresses a service the OS knows by name.
type ServiceRef struct {
	Kind  string `json:"kind"`
	Scope string `json:"scope,omitempty"` // system | user (systemd / launchd); empty otherwise
	Ref   string `json:"ref"`             // unit / label / formula / container name
}

// RefStatus is a service's current state.
type RefStatus struct {
	State     string `json:"state"`
	Managed   bool   `json:"managed"`
	ServiceID string `json:"service_id,omitempty"`
	Message   string `json:"message,omitempty"`
}

// ControlReq is a start / stop / restart request.
type ControlReq struct {
	ServiceRef
	Action string `json:"action"`
}

// Registration describes a service to list.
type Registration struct {
	ServiceRef
	Name        string   `json:"name"`
	GroupName   string   `json:"group_name,omitempty"`
	ConfigPaths []string `json:"config_paths,omitempty"`
	Notes       string   `json:"notes,omitempty"`
	LogPath     string   `json:"log_path,omitempty"` // launchd: the unit's log file
}

// RegisterRes reports the listed service.
type RegisterRes struct {
	ID      string `json:"id"`
	Existed bool   `json:"existed"`
}

// UnregisterRes reports how many listed services were removed.
type UnregisterRes struct {
	Removed int `json:"removed"`
}
