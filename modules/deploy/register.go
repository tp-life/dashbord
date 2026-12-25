package deploy

import (
	"context"

	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/host"

	"dashbord/modules/hostkit/eventx"
	projectscontract "dashbord/modules/projects/contract"
)

var _ host.Registrar = (*Server)(nil)

// Register implements host.Registrar: deploy takes the event bus from the host, publishes its
// capabilities (Caddy / DNS / project detection / host lookup and SSH dial for sibling modules) and
// drops a deleted project's deployments and build artifacts (projects.deleted).
func (s *Server) Register(h host.Context) error {
	if bus := h.Bus(); bus != nil {
		s.SetEvents(bus)
		// Records built without the host's event sink still announce deleted hosts.
		if p, ok := s.Store.(interface {
			HasPublisher() bool
			SetPublisher(func(events.Event))
		}); ok && !p.HasPublisher() {
			p.SetPublisher(bus.Publish)
		}
		eventx.Subscribe(bus, projectscontract.EventDeleted, s.ID(), s.onProjectDeleted)
	}
	s.RegisterCapabilities(h.Broker())
	return nil
}

// onProjectDeleted handles projects.deleted. Tombstones for remote deployments are recorded only
// for a deletion made on this device (see PurgeProjectDeployments).
func (s *Server) onProjectDeleted(_ context.Context, p projectscontract.DeletedEvent) (string, error) {
	if p.ProjectID == "" || s.Store == nil {
		return "", nil
	}
	if err := s.Store.PurgeProjectDeployments(p.ProjectID, p.FromSync); err != nil {
		return "", err
	}
	return "purged deployments of " + p.ProjectID, nil
}
