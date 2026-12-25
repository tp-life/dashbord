package push

import "github.com/tp-life/workbench/host"

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: push delivers the schedule reminders published on the
// host's event bus (schedule.reminder) as Web Push.
func (m *Module) Register(h host.Context) error {
	m.subscribe(h.Bus())
	return nil
}
