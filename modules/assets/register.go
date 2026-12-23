package assets

import "github.com/tp-life/workbench/host"

// capLocalServices is the host capability gating local-volume sources (this host's filesystem).
const capLocalServices = "local.services"

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: assets takes its event bus, AI service (tagging) and the local-volume
// capability from the host and publishes its capabilities.
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	if svc := h.AI(); svc != nil {
		m.AI = svc
	}
	if caps := h.Capabilities(); caps != nil {
		m.LocalAllowed = func() bool { return caps.Available(capLocalServices) }
	}
	m.RegisterCapabilities(h.Broker())
	return nil
}
