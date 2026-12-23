package deploy

import "github.com/tp-life/workbench/host"

var _ host.Registrar = (*Server)(nil)

// Register implements host.Registrar: deploy takes the event bus from the host and publishes its
// capabilities (Caddy / DNS / project detection / host lookup and SSH dial for sibling modules).
func (s *Server) Register(h host.Context) error {
	if bus := h.Bus(); bus != nil {
		s.SetEvents(bus)
	}
	s.RegisterCapabilities(h.Broker())
	return nil
}
