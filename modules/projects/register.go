package projects

import (
	"context"

	"github.com/tp-life/workbench/host"

	"dashbord/modules/hostkit/hostcaps"
)

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: projects takes its event bus, AI service and proxy routing (GitHub API
// and clones go through proxyd when it is connected) from the host and publishes its capabilities.
// Local directory detection is deploy's (deploy.detect_project.v1, see hostkit/hostcaps).
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	if bus := h.Bus(); bus != nil && m.st.publish == nil {
		m.st.SetPublisher(bus.Publish)
	}
	if svc := h.AI(); svc != nil {
		m.AI = svc
	}
	m.ProxyResolver = h.ProxyResolver()
	m.Broker = h.Broker()
	if m.Detect == nil {
		m.Detect = m.detectDir
	}
	if m.DetectPath == nil {
		m.DetectPath = m.detectPath
	}
	m.RegisterCapabilities(h.Broker())
	return nil
}

// detectDir is the quick directory probe (service type + build command); empty when deploy is off.
func (m *Module) detectDir(dir string) (string, string) {
	d, err := hostcaps.DetectProject(context.Background(), m.Broker, m.ID(), hostcaps.DetectProjectArg{Path: dir, DirOnly: true})
	if err != nil {
		return "", ""
	}
	return d.ServiceType, d.BuildCommand
}

// detectPath analyses any local file or directory for deployment defaults.
func (m *Module) detectPath(p string) (LocalDetectInfo, error) {
	d, err := hostcaps.DetectProject(context.Background(), m.Broker, m.ID(), hostcaps.DetectProjectArg{Path: p})
	if err != nil {
		return LocalDetectInfo{}, err
	}
	return LocalDetectInfo{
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
}
