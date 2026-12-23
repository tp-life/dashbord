// Package localsvc is the "本机服务" module: it supervises services and applications on the machine
// running dashbord (systemd / launchd / brew / docker / dashbord-managed processes / attached processes).
// Only services the user explicitly added are shown and controllable.
package localsvc

import (
	"time"

	"dashbord/modules/localsvc/contract"
)

// Normalised runtime states.
const (
	StateRunning  = contract.StateRunning
	StateStopped  = contract.StateStopped
	StateFailed   = contract.StateFailed
	StateStarting = contract.StateStarting
	StateStopping = contract.StateStopping
	StateNotFound = contract.StateNotFound
	StateUnknown  = contract.StateUnknown
)

// Status is the live runtime status of a managed service.
type Status struct {
	State    string    `json:"state"`
	SubState string    `json:"sub_state,omitempty"`
	MainPID  int       `json:"main_pid,omitempty"`
	PIDs     []int     `json:"pids,omitempty"` // every process belonging to the service (when known)
	Since    time.Time `json:"since,omitempty"`
	Enabled  string    `json:"enabled,omitempty"` // enabled / disabled / static / ...
	ExitCode *int      `json:"exit_code,omitempty"`
	Detail   string    `json:"detail,omitempty"`
	Error    string    `json:"error,omitempty"`
}

// Candidate is an installed / running thing found by Discover that can be taken under management.
type Candidate struct {
	Kind        string          `json:"kind"`
	Ref         string          `json:"ref"`
	Scope       string          `json:"scope,omitempty"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	State       string          `json:"state,omitempty"`
	Enabled     string          `json:"enabled,omitempty"`
	PID         int             `json:"pid,omitempty"`
	Engine      string          `json:"engine,omitempty"`
	Match       *LocalMatchRule `json:"match,omitempty"`
	ConfigPaths []string        `json:"config_paths,omitempty"`
	ManagedID   string          `json:"managed_id,omitempty"`

	// Running-process candidates (attach): aggregated over processes sharing the name.
	Procs int    `json:"procs,omitempty"`
	RSS   uint64 `json:"rss,omitempty"`
	User  string `json:"user,omitempty"`
	Ports []int  `json:"ports,omitempty"`
}

// Usage aggregates resource usage across all processes of a service.
type Usage struct {
	CPU     float64 `json:"cpu"`     // percent of one core, summed
	RSS     uint64  `json:"rss"`     // bytes
	MemPct  float64 `json:"mem_pct"` // percent of total RAM
	Procs   int     `json:"procs"`   // process count
	Threads int32   `json:"threads"` // thread count
	Ports   []int   `json:"ports"`   // listening TCP ports
}

// ProcInfo describes one process in a service's process tree.
type ProcInfo struct {
	PID      int32     `json:"pid"`
	PPID     int32     `json:"ppid"`
	Name     string    `json:"name"`
	Cmdline  string    `json:"cmdline"`
	User     string    `json:"user"`
	Status   string    `json:"status"`
	CPU      float64   `json:"cpu"`
	RSS      uint64    `json:"rss"`
	Threads  int32     `json:"threads"`
	FDs      int32     `json:"fds"`
	Started  time.Time `json:"started"`
	Ports    []int     `json:"ports"`
	Children []int32   `json:"children,omitempty"`
}

// Snapshot is the cached live view of a managed service.
type Snapshot struct {
	LocalService
	Status    Status    `json:"status"`
	Usage     Usage     `json:"usage"`
	CheckedAt time.Time `json:"checked_at"`
}

// MetricPoint is one sample in a service's resource history.
type MetricPoint struct {
	T   int64   `json:"t"` // unix ms
	CPU float64 `json:"cpu"`
	RSS uint64  `json:"rss"`
}

// HostInfo is the overall resource view of the local machine.
type HostInfo struct {
	Hostname  string    `json:"hostname"`
	OS        string    `json:"os"`
	Platform  string    `json:"platform"`
	Kernel    string    `json:"kernel"`
	Arch      string    `json:"arch"`
	Uptime    uint64    `json:"uptime"`
	CPUs      int       `json:"cpus"`
	CPU       float64   `json:"cpu"`
	Load1     float64   `json:"load1"`
	Load5     float64   `json:"load5"`
	Load15    float64   `json:"load15"`
	MemTotal  uint64    `json:"mem_total"`
	MemUsed   uint64    `json:"mem_used"`
	MemPct    float64   `json:"mem_pct"`
	DiskTotal uint64    `json:"disk_total"`
	DiskUsed  uint64    `json:"disk_used"`
	DiskPct   float64   `json:"disk_pct"`
	SampledAt time.Time `json:"sampled_at"`
}

// TypeServiceState is published when a managed local service changes state; see ServiceState.
const TypeServiceState = "local.service.state"

// ServiceState is the payload of a TypeServiceState event.
type ServiceState struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	From    string `json:"from"`
	To      string `json:"to"`
	Message string `json:"message,omitempty"`
}
