package deploy

import (
	"context"
	"errors"

	"dashbord/internal/broker"
	"dashbord/internal/module"
)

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
			req, ok := arg.(broker.EnsureCaddyLocalArg)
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
			req, ok := arg.(broker.UpsertWildcardDNSLocalArg)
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
			req, ok := arg.(broker.DetectProjectLocalArg)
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
			return broker.DetectProjectResult{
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
