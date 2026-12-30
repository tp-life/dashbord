// 交付预检读取本机来源与静态配置。预览不会连接目标、运行项目脚本、写文件或探测对外端口。
package deployer

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"time"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
)

// ReviewedSource 是本机进程内用于重新核实来源的证据，独立于浏览器输入和可持久化回执。
type ReviewedSource struct {
	Build                      bool
	Commit, ArtifactID, SHA256 string
	Modified                   time.Time
	Size                       int64
}

// ReviewBuildSource 接收 local、override（string，项目工作目录、临时导入路径），返回提交或文件元数据及本机访问错误。
// 文件夹只追踪项目提交，不递归读取工作区和凭据。缺少提交证据的临时导入必须由页面单独提示。
func ReviewBuildSource(local, override string) (ReviewedSource, error) {
	source := ReviewedSource{Build: true}
	path := strings.TrimSpace(local)
	if strings.TrimSpace(override) != "" {
		path = strings.TrimSpace(override)
	}
	if path == "" {
		return source, nil
	}
	path = expandHome(path)
	info, err := os.Stat(path)
	if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
		return source, errors.New("构建来源不存在或不可读取，请重新选择本机文件或目录")
	}
	if !info.IsDir() {
		source.Modified = info.ModTime()
		source.Size = info.Size()
	} else if strings.TrimSpace(override) == "" {
		source.Commit = detectGitCommit(path)
	}
	return source, nil
}

// reviewedSourceKey 仅由后台任务写入，避免客户端字段替换已核实的证据。
type reviewedSourceKey struct{}

// WithReviewedSource 接收 ctx（任务上下文）和 source（本机证据），返回只读执行上下文，无错误。
func WithReviewedSource(ctx context.Context, source ReviewedSource) context.Context {
	return context.WithValue(ctx, reviewedSourceKey{}, source)
}

// CheckHealthTarget 接收 d（部署实例），返回静态检查结果。原始 URL 可能携带凭据，错误只能给出修正方向。
func CheckHealthTarget(d *deploymodel.Deployment) error {
	target := strings.TrimSpace(d.HealthCheckTarget)
	switch d.HealthCheckType {
	case "", "none":
		return nil
	case "tcp":
		if _, _, err := parseTCPTarget(target); err != nil {
			return errors.New("请核对 TCP 健康检查地址和端口")
		}
	case "http":
		u, err := url.Parse(target)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("请核对 HTTP 健康检查地址")
		}
		if port := u.Port(); port != "" {
			if _, _, err := parseTCPTarget("127.0.0.1:" + port); err != nil {
				return errors.New("HTTP 健康检查端口超出范围")
			}
		}
	default:
		return errors.New("不支持的健康检查方式")
	}
	return nil
}

// verifyReviewedPackage 接收 ctx（已确认任务）与 a（本次加载的归档），返回排队期间来源漂移错误。
// 同一次构建产生的新包由平台和文件校验保护。用户选中的现有包还必须与预览的标识、提交和摘要一致。
func verifyReviewedPackage(ctx context.Context, a *deploymodel.Artifact) error {
	source, ok := ctx.Value(reviewedSourceKey{}).(ReviewedSource)
	if !ok {
		return nil
	}
	if a == nil || source.Commit != a.GitCommit || !source.Build && (source.ArtifactID != a.ID || source.SHA256 != a.SHA256) {
		return delivery.ErrReviewRequired
	}
	return nil
}
