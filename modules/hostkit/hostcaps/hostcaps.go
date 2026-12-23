// Package hostcaps declares deploy's compiled-only, in-process capabilities that pass hostkit types
// (SSH clients, host records, artifact mappings) and so cannot be JSON contracts. Providers register
// them with broker.ProvideWithLocal; callers go through the helpers here, which declare nothing and
// hold no state. Only hostkit and kernel types cross this boundary (service-registry guardrail).
package hostcaps

import (
	"context"
	"errors"
	"fmt"

	"github.com/tp-life/workbench/broker"

	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

// Capability IDs (provider: deploy).
const (
	EnsureCaddyV1       = "deploy.ensure_caddy.v1"
	UpsertWildcardDNSV1 = "deploy.upsert_wildcard_dns.v1"
	DetectProjectV1     = "deploy.detect_project.v1"
	HostDialV1          = "deploy.host_dial.v1"
)

// EnsureCaddyArg is the deploy.ensure_caddy.v1 argument.
type EnsureCaddyArg struct {
	Client *sshkit.Client
	Emit   func(string)
}

// UpsertWildcardDNSArg is the deploy.upsert_wildcard_dns.v1 argument.
type UpsertWildcardDNSArg struct {
	Host     *model.Host
	Client   *sshkit.Client
	Name     string
	Override string
	Emit     func(string)
}

// DetectProjectArg is the deploy.detect_project.v1 argument: DirOnly runs the quick directory probe
// (service type + build command), otherwise any file or directory is analysed.
type DetectProjectArg struct {
	Path    string
	DirOnly bool
}

// DetectedProject is the deploy.detect_project.v1 result.
type DetectedProject struct {
	Name                string
	Slug                string
	ServiceType         string
	Framework           string
	BuildCommand        string
	ArtifactMappings    []model.ArtifactMapping
	DefaultExecStart    string
	PostExtractCmd      string
	DefaultRemoteDir    string
	DefaultDockerConfig model.DockerConfig
}

// HostDialArg is the deploy.host_dial.v1 argument; the result is an open *sshkit.Client the caller
// closes.
type HostDialArg struct {
	HostID string
}

func call(ctx context.Context, b *broker.Broker, callerID, id string, arg any) (any, error) {
	if b == nil {
		return nil, fmt.Errorf("%w: %s (no broker)", broker.ErrCapabilityUnavailable, id)
	}
	return b.CallLocal(ctx, broker.BuiltinCaller(callerID), id, arg)
}

// EnsureCaddy calls deploy.ensure_caddy.v1.
func EnsureCaddy(ctx context.Context, b *broker.Broker, callerID string, arg EnsureCaddyArg) error {
	_, err := call(ctx, b, callerID, EnsureCaddyV1, arg)
	return err
}

// UpsertWildcardDNS calls deploy.upsert_wildcard_dns.v1.
func UpsertWildcardDNS(ctx context.Context, b *broker.Broker, callerID string, arg UpsertWildcardDNSArg) error {
	_, err := call(ctx, b, callerID, UpsertWildcardDNSV1, arg)
	return err
}

// DetectProject calls deploy.detect_project.v1.
func DetectProject(ctx context.Context, b *broker.Broker, callerID string, arg DetectProjectArg) (DetectedProject, error) {
	res, err := call(ctx, b, callerID, DetectProjectV1, arg)
	if err != nil {
		return DetectedProject{}, err
	}
	d, ok := res.(DetectedProject)
	if !ok {
		return DetectedProject{}, errors.New("unexpected " + DetectProjectV1 + " response")
	}
	return d, nil
}

// HostDial calls deploy.host_dial.v1.
func HostDial(ctx context.Context, b *broker.Broker, callerID string, arg HostDialArg) (*sshkit.Client, error) {
	res, err := call(ctx, b, callerID, HostDialV1, arg)
	if err != nil {
		return nil, err
	}
	c, ok := res.(*sshkit.Client)
	if !ok || c == nil {
		return nil, errors.New("unexpected " + HostDialV1 + " response")
	}
	return c, nil
}
