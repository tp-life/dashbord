package projects

import "github.com/tp-life/workbench/host"

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: projects takes its event bus, AI service and proxy routing (GitHub API
// and clones go through proxyd when it is connected) from the host and publishes its capabilities.
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	if svc := h.AI(); svc != nil {
		m.AI = svc
	}
	m.ProxyResolver = h.ProxyResolver()
	m.Broker = h.Broker()
	m.RegisterCapabilities(h.Broker())
	return nil
}
