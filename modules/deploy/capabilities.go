package deploy

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"

	"dashbord/modules/deploy/contract"
	"dashbord/modules/hostkit/hostcaps"
	"dashbord/modules/hostkit/sshkit"
)

// hostDialTimeout bounds deploy.host_dial.v1's SSH handshake.
const hostDialTimeout = 15 * time.Second

// RegisterCapabilities publishes deploy's compiled-only infrastructure capabilities (declared in
// manifest.go) and `deploy.host_lookup.v1`, so sibling modules (frp, projects, notes) reach them
// through the broker instead of host wiring.
func (s *Server) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	man := s.Manifest()

	_ = b.ProvideWithLocal(
		contract.ModuleID,
		man.MustCapability(hostcaps.EnsureCaddyV1),
		nil,
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(hostcaps.EnsureCaddyArg)
			if !ok {
				return nil, errors.New("invalid EnsureCaddyArg")
			}
			return nil, s.EnsureCaddy(ctx, req.Client, req.Emit)
		},
	)

	_ = b.ProvideWithLocal(
		contract.ModuleID,
		man.MustCapability(hostcaps.UpsertWildcardDNSV1),
		nil,
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(hostcaps.UpsertWildcardDNSArg)
			if !ok {
				return nil, errors.New("invalid UpsertWildcardDNSArg")
			}
			return nil, s.UpsertWildcardDNS(ctx, req.Host, req.Client, req.Name, req.Override, req.Emit)
		},
	)

	_ = b.ProvideWithLocal(
		contract.ModuleID,
		man.MustCapability(hostcaps.DetectProjectV1),
		nil,
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(hostcaps.DetectProjectArg)
			if !ok {
				return nil, errors.New("invalid DetectProjectArg")
			}
			var d DetectedProject
			if req.DirOnly {
				d = DetectLocalProject(req.Path)
			} else {
				var err error
				d, err = DetectLocalPath(req.Path)
				if err != nil {
					return nil, err
				}
			}
			return hostcaps.DetectedProject{
				Name:                d.Name,
				Slug:                d.Slug,
				ServiceType:         d.ServiceType,
				Framework:           d.Framework,
				BuildCommand:        d.BuildCommand,
				ArtifactMappings:    d.ArtifactMappings,
				DefaultExecStart:    d.DefaultExecStart,
				PostExtractCmd:      d.PostExtractCmd,
				DefaultRemoteDir:    d.DefaultRemoteDir,
				DefaultDockerConfig: d.DefaultDockerConfig,
			}, nil
		},
	)

	_ = contract.HostLookupV1.Provide(b, contract.ModuleID, man.MustCapability(contract.HostLookupV1.ID),
		func(_ context.Context, _ broker.Caller, req contract.HostLookupReq) (contract.HostLookupRes, error) {
			h, err := s.Store.GetHost(strings.TrimSpace(req.ID))
			if err != nil || h == nil {
				return contract.HostLookupRes{}, nil
			}
			return contract.HostLookupRes{Found: true, Name: h.Name}, nil
		})

	_ = b.ProvideWithLocal(
		contract.ModuleID,
		man.MustCapability(hostcaps.HostDialV1),
		nil,
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(hostcaps.HostDialArg)
			if !ok {
				return nil, errors.New("invalid HostDialArg")
			}
			h, err := s.Store.GetHost(strings.TrimSpace(req.HostID))
			if err != nil {
				return nil, err
			}
			return sshkit.DialContext(ctx, h, hostDialTimeout)
		},
	)
}
