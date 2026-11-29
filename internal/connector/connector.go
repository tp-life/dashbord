// Package connector is the framework for integrating external local tools (proxyd, tailscale, ...)
// into dashbord without merging them: each tool keeps running as its own process and is reached
// through one of three transports —
//
//   - HTTP (HTTPClient): tools with a local API, e.g. proxyd;
//   - CLI (Executor): tools that only ship a command line, run locally or on a managed host over SSH;
//   - File (FileTarget): tools configured only through a file (reserved; no integration uses it yet).
//
// An Integration describes its settings (Spec), validates connectivity (Check) and mounts its own
// routes. The Manager stores configs, runs health checks, and exposes the settings API; integrations
// stay hidden from the shell until the user enables them.
package connector

import (
	"context"
	"time"

	"github.com/go-chi/chi/v5"
)

// Transport kinds.
const (
	KindHTTP = "http"
	KindCLI  = "cli"
	KindFile = "file"
)

// Health states.
const (
	StateOK       = "ok"
	StateError    = "error"
	StateUnknown  = "unknown"
	StateDisabled = "disabled"
)

// Field types understood by the generic settings form.
const (
	FieldText     = "text"
	FieldURL      = "url"
	FieldPassword = "password" // secret; never returned by the API
	FieldSelect   = "select"
	FieldTarget   = "target" // execution target: "local" or "host:<hostID>"
)

// Option is one choice of a select field.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Field describes one configuration input. Secret fields are stored in Config.Secrets.
type Field struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Type        string   `json:"type"`
	Default     string   `json:"default,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	Help        string   `json:"help,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Options     []Option `json:"options,omitempty"`
}

// Secret reports whether the field holds a credential.
func (f Field) Secret() bool { return f.Type == FieldPassword }

// ServiceRef points at the local service that runs the tool so its page can start/stop it and show
// logs through the local services module.
type ServiceRef struct {
	Kind  string `json:"kind"`  // systemd | launchd | brew | docker
	Scope string `json:"scope"` // system | user
	Ref   string `json:"ref"`   // unit / label / formula / container
	Name  string `json:"name"`  // display name
}

// Spec is the static description of an integration.
type Spec struct {
	ID          string       `json:"id"`
	Title       string       `json:"title"`
	Description string       `json:"description"`
	Kind        string       `json:"kind"`
	Fields      []Field      `json:"fields"`
	Services    []ServiceRef `json:"services,omitempty"`
	// Docs is optional setup guidance shown in the settings form.
	Docs string `json:"docs,omitempty"`
}

// Config is the user's saved configuration for one integration.
type Config struct {
	Enabled  bool
	Settings map[string]string
	Secrets  map[string]string
}

// Get returns a setting or secret value, falling back to the field default in spec.
func (c Config) Get(spec Spec, key string) string {
	if v := c.Secrets[key]; v != "" {
		return v
	}
	if v := c.Settings[key]; v != "" {
		return v
	}
	for _, f := range spec.Fields {
		if f.Key == key {
			return f.Default
		}
	}
	return ""
}

// Status is the result of a health check.
type Status struct {
	State        string    `json:"state"`
	Message      string    `json:"message,omitempty"`
	Version      string    `json:"version,omitempty"`
	Capabilities []string  `json:"capabilities,omitempty"`
	CheckedAt    time.Time `json:"checked_at"`
}

// Has reports whether the connected tool advertised capability c.
func (s Status) Has(c string) bool {
	for _, x := range s.Capabilities {
		if x == c {
			return true
		}
	}
	return false
}

// Integration is implemented by every external-tool module.
type Integration interface {
	// ID is the stable identifier, also the route prefix /api/x/<id>.
	ID() string
	Spec() Spec
	// Configure applies the saved config; called at startup and after every save.
	Configure(cfg Config)
	// Check probes connectivity with cfg (possibly unsaved, from the "test" button).
	Check(ctx context.Context, cfg Config) Status
	// Mount registers the integration's routes; the manager mounts them under /api/x/<id> and
	// rejects requests while the integration is disabled.
	Mount(r chi.Router)
	Close() error
}
