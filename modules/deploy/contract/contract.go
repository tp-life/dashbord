// Package contract is deploy's public capability contract: IDs and request/response shapes only.
// The in-process capabilities that pass SSH clients and host records live in
// dashbord/modules/hostkit/hostcaps.
package contract

import "github.com/tp-life/workbench/broker"

// ModuleID is the provider module's ID.
const ModuleID = "deploy"

// HostLookupV1 resolves a deploy host (机器) ID to its display name (compiled_only).
var HostLookupV1 = broker.Cap[HostLookupReq, HostLookupRes]("deploy.host_lookup.v1")

// Events emitted by deploy.
const (
	// EventHostDeleted is published after a deploy host (机器) was deleted on this device (payload
	// HostDeletedEvent): modules holding records of that host drop them.
	EventHostDeleted = "deploy.host_deleted"
)

// HostDeletedEvent is EventHostDeleted's payload.
type HostDeletedEvent struct {
	HostID string `json:"host_id"`
}

// HostLookupReq names a host.
type HostLookupReq struct {
	ID string `json:"id"`
}

// HostLookupRes is the host's display name; Found is false for unknown or deleted hosts.
type HostLookupRes struct {
	Found bool   `json:"found"`
	Name  string `json:"name,omitempty"`
}
