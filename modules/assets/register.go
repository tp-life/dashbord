package assets

import "github.com/tp-life/workbench/host"

// capLocalServices is the host capability gating local-volume sources (this host's filesystem).
const (
	capLocalServices = "local.services"
	capPrivateNet    = "net.private"
)

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: assets takes its event bus, AI service (tagging), broker and the
// local-volume capability from the host and publishes its capabilities. Importing from 收藏 goes
// through collect.get_item.v1 / collect.local_file.v1.
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	if svc := h.AI(); svc != nil {
		m.AI = svc
	}
	if caps := h.Capabilities(); caps != nil {
		m.LocalAllowed = func() bool { return caps.Available(capLocalServices) }
		m.PublicOnly = func() bool { return !caps.Available(capPrivateNet) }
	}
	m.Broker = h.Broker()
	m.RegisterCapabilities(h.Broker())
	return nil
}
