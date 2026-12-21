package deploy

import (
	"context"
	"errors"
	"github.com/tp-life/dashbord/modules/hostkit/model"
	"github.com/tp-life/dashbord/modules/hostkit/sshkit"

	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/module"
)

// EnsureCaddyLocalArg is the in-process argument of deploy.ensure_caddy.v1.
type EnsureCaddyLocalArg struct {
	Client *sshkit.Client
	Emit   func(string)
}

// UpsertWildcardDNSLocalArg is the in-process argument of deploy.upsert_wildcard_dns.v1.
type UpsertWildcardDNSLocalArg struct {
	Host     *model.Host
	Client   *sshkit.Client
	Name     string
	Override string
	Emit     func(string)
}

// DetectProjectLocalArg inspects a local directory or single file via deploy.detect_project.v1.
type DetectProjectLocalArg struct {
	Path    string
	DirOnly bool
}

// DetectProjectResult is the transport-neutral deployment metadata returned by deploy.detect_project.v1.
type DetectProjectResult struct {
	Name                string                  `json:"name"`
	Slug                string                  `json:"slug"`
	ServiceType         string                  `json:"service_type"`
	Framework           string                  `json:"framework"`
	BuildCommand        string                  `json:"build_command"`
	ArtifactMappings    []model.ArtifactMapping `json:"artifact_mappings"`
	DefaultExecStart    string                  `json:"default_exec_start"`
	PostExtractCmd      string                  `json:"post_extract_cmd"`
	DefaultRemoteDir    string                  `json:"default_remote_dir"`
	DefaultDockerConfig model.DockerConfig      `json:"default_docker_config"`
}

// RegisterCapabilities publishes deploy's compiled-only infrastructure capabilities (`deploy.ensure_caddy.v1`,
// `deploy.upsert_wildcard_dns.v1`, `deploy.detect_project.v1`) so sibling modules (`frp`, `projects`)
// invoke them via CapabilityBroker with Gate 2 & Gate 4 protection rather than direct function/struct wiring.
func (s *Server) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	_ = b.ProvideWithLocal(
		"deploy",
		module.CapabilitySpec{
			ID:          "deploy.ensure_caddy.v1",
			Title:       "远端主机自动检测与安装 Caddy",
			Description: "通过托管 SSH 会话在目标主机检测并按需初始化 Caddy 反向代理（仅限编译期受信任模块）",
			Effect:      "privileged",
			Visibility:  "compiled_only",
		},
		nil,
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(EnsureCaddyLocalArg)
			if !ok {
				return nil, errors.New("invalid EnsureCaddyLocalArg")
			}
			return nil, s.EnsureCaddy(ctx, req.Client, req.Emit)
		},
	)

	_ = b.ProvideWithLocal(
		"deploy",
		module.CapabilitySpec{
			ID:          "deploy.upsert_wildcard_dns.v1",
			Title:       "自动配置 Cloudflare 泛解析记录",
			Description: "为部署主机或 FRP 穿透节点写入 Cloudflare DNS 解析记录（仅限编译期受信任模块）",
			Effect:      "write",
			Visibility:  "compiled_only",
		},
		nil,
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(UpsertWildcardDNSLocalArg)
			if !ok {
				return nil, errors.New("invalid UpsertWildcardDNSLocalArg")
			}
			return nil, s.UpsertWildcardDNS(ctx, req.Host, req.Client, req.Name, req.Override, req.Emit)
		},
	)

	_ = b.ProvideWithLocal(
		"deploy",
		module.CapabilitySpec{
			ID:          "deploy.detect_project.v1",
			Title:       "推断本地目录或单文件构建与部署配置",
			Description: "分析本地仓库或构建产物目录的服务类型、框架、默认构建命令与产物映射（仅限编译期项目模块调用）",
			Effect:      "read",
			Visibility:  "compiled_only",
		},
		nil,
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(DetectProjectLocalArg)
			if !ok {
				return nil, errors.New("invalid DetectProjectLocalArg")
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
			return DetectProjectResult{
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
}
