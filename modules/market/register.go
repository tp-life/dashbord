package market

import "github.com/tp-life/workbench/host"

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: market takes its event bus, AI service, broker and proxy
// routing (crypto exchanges go through proxyd when it is connected) from the host and publishes its
// capabilities.
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	m.Broker = h.Broker()
	if svc := h.AI(); svc != nil {
		m.AI = svc
	}
	m.net.Resolve = h.ProxyResolver()
	m.RegisterCapabilities(h.Broker())
	return nil
}
