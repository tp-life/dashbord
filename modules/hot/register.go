package hot

import "github.com/tp-life/workbench/host"

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: hot takes its event bus, AI service, broker and proxy routing
// from the host and publishes its capabilities. Notes, todos and page reading go through the broker
// (notes.create.v1, schedule.create_todo.v1, rss.extract_page.v1 / rss.html_to_markdown.v1).
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	m.Broker = h.Broker()
	if svc := h.AI(); svc != nil {
		m.AI = svc
	}
	m.ProxyResolver = h.ProxyResolver()
	m.RegisterCapabilities(h.Broker())
	return nil
}
