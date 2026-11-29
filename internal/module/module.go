// Package module defines the contract between the panel shell (internal/core) and top-level feature modules.
package module

import (
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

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

// PanelSettingsListener is optionally implemented by modules that react to panel settings changes.
type PanelSettingsListener interface {
	OnPanelSettings(ps *store.PanelSettings)
}
