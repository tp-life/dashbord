package codelab

import (
	"context"
	"errors"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/module"

	notescontract "dashbord/modules/notes/contract"
	projectscontract "dashbord/modules/projects/contract"
)

// capFileBrowser is the host capability for reading this host's filesystem.
const capFileBrowser = "deploy.fs"

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: codelab takes its event bus, AI service, broker and the
// host-filesystem capability from the host and publishes its capabilities. Notes are
// written through notes.create.v1.
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	m.Broker = h.Broker()
	if svc := h.AI(); svc != nil {
		m.AI = svc
	}
	if caps := h.Capabilities(); caps != nil {
		m.LocalAllowed = func() bool { return caps.Available(capFileBrowser) }
	}
	notescontract.CreateV1.Consume(h.Broker(), m.ID())
	projectscontract.LocalRefsV1.Consume(h.Broker(), m.ID())
	m.RegisterCapabilities(h.Broker())
	return nil
}

// createNote saves md as a new top-level note through notes.create.v1.
func (m *Module) createNote(ctx context.Context, title, md string) (notescontract.Note, error) {
	return notescontract.CreateV1.Invoke(ctx, m.Broker, m.ID(), notescontract.CreateReq{Title: title, Markdown: md})
}

// noteUnavailable reports whether a failed note save means notes is switched off or not installed.
func noteUnavailable(err error) bool {
	return errors.Is(err, module.ErrModuleDisabled) || broker.IsUnavailable(err)
}
