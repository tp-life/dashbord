package practice

import (
	"context"
	"errors"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/module"

	codelabcontract "dashbord/modules/codelab/contract"
	notescontract "dashbord/modules/notes/contract"
)

var _ host.Registrar = (*Module)(nil)

// capCodeRunner is the host capability gating local code execution (server profile).
const capCodeRunner = "practice.run"

// Register implements host.Registrar: practice takes its event bus, AI service, broker and the
// code-runner gate from the host and publishes its capabilities. Notes are written through
// notes.create.v1; codelab's completed steps count towards the streak (codelab.activity.v1).
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	m.Broker = h.Broker()
	if svc := h.AI(); svc != nil {
		m.AI = svc
	}
	if caps := h.Capabilities(); caps != nil {
		// Running code on a server needs the host's practice.run capability.
		RunGuard = func() error { return caps.Check(capCodeRunner) }
	}
	notescontract.CreateV1.Consume(h.Broker(), m.ID())
	codelabcontract.ActivityV1.Consume(h.Broker(), m.ID())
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
