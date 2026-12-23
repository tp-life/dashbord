package github

import "github.com/tp-life/workbench/host"

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: github takes its event bus and AI service from the host and publishes
// its capabilities.
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	if svc := h.AI(); svc != nil {
		m.AI = svc
	}
	m.RegisterCapabilities(h.Broker())
	return nil
}
