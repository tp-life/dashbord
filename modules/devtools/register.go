package devtools

import "github.com/tp-life/workbench/host"

// capPrivateNet is the host capability allowing the debugger to reach private addresses.
const capPrivateNet = "net.private"

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: devtools takes its event bus, broker, proxy routing and the
// private-network capability from the host and publishes its capabilities.
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	m.Broker = h.Broker()
	m.ProxyResolver = h.ProxyResolver()
	if caps := h.Capabilities(); caps != nil {
		m.PublicOnly = func() bool { return !caps.Available(capPrivateNet) }
	}
	m.RegisterCapabilities(h.Broker())
	return nil
}
