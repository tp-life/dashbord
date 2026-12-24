package collect

import (
	"context"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/module"

	notescontract "dashbord/modules/notes/contract"
)

// capPrivateNet is the host capability allowing outbound requests to private addresses.
const capPrivateNet = "net.private"

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: collect takes its event bus, AI service, broker and host
// capabilities from the host and publishes its capabilities. Notes are written through
// notes.create.v1; reader articles are collected through the rss.article_ref / find_article /
// starred_articles / clear_later capabilities.
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	m.Broker = h.Broker()
	m.subscribeNotes(h.Bus())
	m.installNoteLookups(h.Broker())
	if svc := h.AI(); svc != nil {
		m.AI = svc
	}
	if caps := h.Capabilities(); caps != nil {
		m.PublicOnly = func() bool { return !caps.Available(capPrivateNet) }
	}
	m.RSS = rssBridge{m}
	// Page extraction is 阅读's; file bodies sync through the host's encrypted bucket.
	if m.Pages == nil {
		m.Pages = rssPages{m}
	}
	if m.Blobs == nil {
		m.Blobs = hostBlobs{h}
	}
	if m.DeviceName == nil {
		m.DeviceName = hostDeviceName(h)
	}
	m.RegisterCapabilities(h.Broker())
	return nil
}

// createNote saves md as a new note through notes.create.v1; module.ErrModuleDisabled when notes is
// switched off or not installed.
func (m *Module) createNote(ctx context.Context, parentID, title, md string) (*CreatedNote, error) {
	n, err := notescontract.CreateV1.Invoke(ctx, m.Broker, m.ID(), notescontract.CreateReq{ParentID: parentID, Title: title, Markdown: md})
	if broker.IsUnavailable(err) {
		return nil, module.ErrModuleDisabled
	}
	if err != nil {
		return nil, err
	}
	return &CreatedNote{ID: n.ID, Title: n.Title, Content: n.Content}, nil
}
