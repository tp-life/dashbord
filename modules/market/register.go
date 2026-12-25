package market

import (
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/host"
)

// proxydConnector is the connector whose state changes the proxy routing market uses.
const proxydConnector = "proxyd"

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: market takes its event bus, AI service, broker and proxy
// routing (crypto exchanges go through proxyd when it is connected) from the host and publishes its
// capabilities. A proxyd connect / disconnect drops the cached routing decision.
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	m.Broker = h.Broker()
	m.installNoteLookups(h.Broker())
	if svc := h.AI(); svc != nil {
		m.AI = svc
	}
	m.net.Resolve = h.ProxyResolver()
	if bus := h.Bus(); bus != nil {
		bus.Tap(func(ev events.Event) {
			if cs, ok := ev.Payload.(events.ConnectorStatus); ok && ev.Type == events.TypeConnectorStatus && cs.ID == proxydConnector {
				m.OnProxyChange()
			}
		})
	}
	m.RegisterCapabilities(h.Broker())
	return nil
}
