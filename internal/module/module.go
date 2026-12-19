// Package module defines the contract between the panel shell (internal/core) and top-level feature modules.
package module

import (
	"errors"
	"net/http"

	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// ErrModuleDisabled is returned by cross-module sinks (e.g. NoteSink) when the target
// module has been disabled on this device via the feature switch.
var ErrModuleDisabled = errors.New("module_disabled")

// Lifecycle is optionally implemented by modules with background work that can be paused
// and resumed via the per-device feature switch. Start and Stop must be idempotent and safe
// to call repeatedly without leaking goroutines.
type Lifecycle interface {
	Start()
	Stop()
}

// Module is a top-level feature area (e.g. remote deploy, local services).
type Module interface {
	// ID is a short stable identifier ("deploy", "local").
	ID() string
	// Mount registers the module's routes on the /api router. Requests have already passed
	// the Host/Origin guard and panel authentication.
	Mount(r chi.Router)
	// Close stops background goroutines owned by the module.
	Close() error
}

// HomeBlockSpec declaratively registers a workbench home block owned by a module, eliminating
// dual-end manual block/feature lists in cmd/dashbord/main.go and HomeModule.tsx.
type HomeBlockSpec struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	FeatureID   string `json:"feature_id,omitempty"`
	Priority    int    `json:"priority"`     // lower appears earlier on default home grid
	DefaultSpan int    `json:"default_span"` // 3 | 4 | 6 | 8 | 12 (defaults to 6)
	DefaultSide bool   `json:"default_side,omitempty"`
	Lead        bool   `json:"lead,omitempty"`
}

// HomeContributor is optionally implemented by modules that place summary or custom widgets on Home.
type HomeContributor interface {
	HomeBlocks() []HomeBlockSpec
}

// CapabilitySpec declares a versioned cross-module capability (<module>.<action>.v<N>) exposed via CapabilityBroker.
type CapabilitySpec struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	Description     string `json:"description,omitempty"`
	Effect          string `json:"effect,omitempty"`            // "read" | "write" | "privileged"
	Visibility      string `json:"visibility,omitempty"`        // "public" | "compiled_only"
	RequiredHostCap string `json:"required_host_cap,omitempty"` // optional features.Cap* gate
	PermissionLabel string `json:"permission_label,omitempty"`
}

// SlotSpec declares an extension slot where other modules or plugins may inject actions, slash items, data sources, or sandbox cards.
type SlotSpec struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Kind        string `json:"kind"` // "action" | "slash-command" | "data-source" | "card"
	Description string `json:"description,omitempty"`
}

// SlotContribution describes an item contributed into a target SlotSpec.
type SlotContribution struct {
	Target string `json:"target"`
	ID     string `json:"id"`
	Label  string `json:"label"`
	Icon   string `json:"icon,omitempty"`
	Kind   string `json:"kind,omitempty"`
}

// PanelSettingsListener is optionally implemented by modules that react to panel settings changes.
type PanelSettingsListener interface {
	OnPanelSettings(ps *store.PanelSettings)
}

// Module kinds reported in the manifest.
const (
	KindBuiltin   = "builtin"   // first-party feature area (deploy, local)
	KindConnector = "connector" // integration with an external tool (proxyd, tailscale, ...)
	KindPlugin    = "plugin"    // frontend ESM plugin
	KindSystem    = "system"    // infrastructure with routes but no UI module of its own
)

// Manifest describes a module to the web shell so it can register modules dynamically.
type Manifest struct {
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	Description string          `json:"description,omitempty"`
	Kind        string          `json:"kind"`
	// Enabled is false for connectors the user has not turned on; the shell hides them.
	Enabled bool `json:"enabled"`
	// State is the connector health: ok | error | unknown | disabled (builtin modules: ok).
	State        string           `json:"state,omitempty"`
	Message      string           `json:"message,omitempty"`
	HomeBlocks   []HomeBlockSpec  `json:"home_blocks,omitempty"`
	Capabilities []CapabilitySpec `json:"capabilities,omitempty"`
	Slots        []SlotSpec       `json:"slots,omitempty"`
}

// Describer is optionally implemented by modules to provide a richer manifest.
// Modules that do not implement it are reported as enabled builtin modules titled by their ID.
type Describer interface {
	Manifest() Manifest
}

// Describe returns m's manifest, falling back to a builtin default and populating HomeBlocks
// automatically when m implements HomeContributor.
func Describe(m Module) Manifest {
	man := Manifest{ID: m.ID(), Title: m.ID(), Kind: KindBuiltin, Enabled: true, State: "ok"}
	if d, ok := m.(Describer); ok {
		man = d.Manifest()
		if man.ID == "" {
			man.ID = m.ID()
		}
	}
	if hc, ok := m.(HomeContributor); ok && len(man.HomeBlocks) == 0 {
		man.HomeBlocks = hc.HomeBlocks()
	}
	return man
}

// ManifestProvider is implemented by modules that host several UI modules (the connector manager
// reports one manifest per integration in addition to its own).
type ManifestProvider interface {
	Manifests() []Manifest
}

// RootMounter is implemented by modules serving routes outside /api (e.g. plugin package files).
// auth is the panel's API authentication middleware and must guard every such route.
type RootMounter interface {
	MountRoot(r chi.Router, auth func(http.Handler) http.Handler)
}

// UngatedMounter is optionally implemented by modules that expose shared cross-module API routes
// (such as global GitHub credentials and Git accounts) that must stay reachable even when the
// owning feature module is disabled via the per-device feature switch.
type UngatedMounter interface {
	MountUngated(r chi.Router)
}

// APIHandlerAware is implemented by modules that re-dispatch requests to other modules' handlers
// (the plugin host API reuses the builtin schedule / todo routes).
type APIHandlerAware interface {
	SetAPIHandler(h http.Handler)
}
