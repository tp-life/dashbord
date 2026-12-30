// 交付预检读取本机来源与静态配置。预览不会连接目标、运行项目脚本、写文件或探测对外端口。
package deployer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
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
	Version, Arch, BuildDigest string
	// 文件身份和记录摘要仅在进程内使用，不包含在网页预览、回执、同步或备份中。
	identity os.FileInfo
	record   [sha256.Size]byte
	Modified time.Time
	Size     int64
}

// Matches 接收 next（复查时的来源快照），返回是否仍在使用同一份输入，无异常。
// 目录内的普通构建会更改目录时间，不能因此废弃整个批次。路径重绑或单文件可执行位变化则必须重新预览。
func (s ReviewedSource) Matches(next ReviewedSource) bool {
	a, b := s.identity, next.identity
	s.identity, next.identity = nil, nil
	if s != next {
		return false
	}
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return os.SameFile(a, b) && a.Mode() == b.Mode()
}

// reviewedFileDigest 接收 ctx（取证期限）、path（本机文件路径）与 before（首次检查的文件），返回内容摘要或取消、漂移、读取错误。
// 按固定大小分块读取以便取消大包预检。前后均核对打开的文件与目录项，拒绝读到另一个同名文件。
func reviewedFileDigest(ctx context.Context, path string, before os.FileInfo) (string, error) {
	return copyReviewedFile(ctx, path, before, io.Discard)
}

// copyReviewedFile 接收 ctx（context.Context，取消信号）、path（string，源路径）、before（os.FileInfo，初始身份）
// 和 dst（io.Writer，预检时丢弃，执行时为私有副本）。返回写入字节的摘要或读取、写入、来源漂移及取消错误。
// 只打开原文件一次，保证计算摘要和准备传输使用同一批字节，检查结束后不再通过原路径重新取包。
func copyReviewedFile(ctx context.Context, path string, before os.FileInfo, dst io.Writer) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	first, err := f.Stat()
	if err != nil || !first.Mode().IsRegular() || !os.SameFile(before, first) {
		return "", delivery.ErrReviewRequired
	}
	hash := sha256.New()
	output := io.MultiWriter(dst, hash)
	buf := make([]byte, 128*1024)
	var copied int64
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, readErr := f.Read(buf)
		copied += int64(n)
		// 读取过程中源文件可能持续增长。超过初始长度便终止，避免临时副本耗尽磁盘。
		if copied > before.Size() {
			return "", delivery.ErrReviewRequired
		}
		if n > 0 {
			if _, err := output.Write(buf[:n]); err != nil {
				return "", err
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", readErr
		}
	}
	after, err := os.Lstat(path)
	if err != nil || copied != before.Size() || !os.SameFile(before, after) || after.Mode() != before.Mode() ||
		after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return "", delivery.ErrReviewRequired
	}
	return hex.EncodeToString(hash.Sum(nil)), ctx.Err()
}

// ReviewBuildSource 接收 ctx（预检上下文）与 local、override（项目路径、临时导入路径），返回来源证据或读取错误。
// 目录核对物理身份及项目提交，不递归读取凭据。直接导入文件同时核对内容，防止保留时间和长度的替换。
func ReviewBuildSource(ctx context.Context, local, override string) (ReviewedSource, error) {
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
	source.identity = info
	if !info.IsDir() {
		source.SHA256, err = reviewedFileDigest(ctx, path, info)
		if err != nil {
			if ctx.Err() != nil {
				return source, ctx.Err()
			}
			return source, errors.New("无法核对本机文件内容，请重新选择后预览")
		}
		source.Modified = info.ModTime()
		source.Size = info.Size()
	} else if strings.TrimSpace(override) == "" {
		source.Commit = detectGitCommit(path)
	}
	return source, ctx.Err()
}

// reviewedArchive 接收 a（同一次读取且已核对的归档记录），返回可比较的执行证据或清单编码错误。
// 版本、架构、构建参数、路径与增量清单都会影响实际交付。备注、钉选及动态引用数不参与确认。
func reviewedArchive(a *deploymodel.Artifact) (ReviewedSource, error) {
	if a == nil || a.ID == "" || a.SHA256 == "" || a.Manifest == nil {
		return ReviewedSource{}, delivery.ErrReviewRequired
	}
	snapshot := *a
	snapshot.Pinned, snapshot.Notes, snapshot.Protection, snapshot.References = false, "", "", 0
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return ReviewedSource{}, delivery.ErrReviewRequired
	}
	return ReviewedSource{ArtifactID: a.ID, SHA256: a.SHA256, Commit: a.GitCommit, Version: a.Version,
		Arch: a.Arch, BuildDigest: a.BuildDigest, record: sha256.Sum256(raw)}, nil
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
	if a == nil || source.Commit != a.GitCommit {
		return delivery.ErrReviewRequired
	}
	if !source.Build {
		current, err := reviewedArchive(a)
		if err != nil || !source.Matches(current) {
			return delivery.ErrReviewRequired
		}
	}
	return nil
}
