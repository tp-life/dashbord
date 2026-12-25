package books

import "github.com/tp-life/workbench/host"

// Host capabilities books checks.
const (
	capPrivateNet  = "net.private" // URL imports may reach private addresses
	capFileBrowser = "deploy.fs"   // a watched library folder on this host may be read
)

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: books takes its event bus, AI service, broker and host
// capabilities from the host and publishes its capabilities. Exported annotations are written
// through notes.create.v1.
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	m.Broker = h.Broker()
	if svc := h.AI(); svc != nil {
		m.AI = svc
	}
	if caps := h.Capabilities(); caps != nil {
		m.PublicOnly = func() bool { return !caps.Available(capPrivateNet) }
		m.LocalFS = func() bool { return caps.Available(capFileBrowser) }
	}
	// Book files sync through the host's encrypted bucket; reading chats live in 阅读's
	// reading_chats table (rss.get_chat.v1 / rss.save_chat.v1); fetches use 阅读's proxy routing.
	if m.Blobs == nil {
		m.Blobs = hostBlobs{h}
	}
	if m.Chats == nil {
		m.Chats = rssChats{m}
	}
	if m.DeviceInfo == nil {
		m.DeviceInfo = h.DeviceInfo
	}
	if m.ClientFor == nil {
		m.ClientFor = m.rssClient
	}
	m.RegisterCapabilities(h.Broker())
	return nil
}
