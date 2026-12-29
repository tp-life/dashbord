// 安装包经本机缓存或由远端拉取，缓存与临时上传目录均可再生，不纳入同步。
package frp

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/google/uuid"

	frpkit "dashbord/modules/frp/kit"
	"dashbord/modules/hostkit/sshkit"
)

// 默认让目标机下载，网络受限时允许自动改为本机下载并上传。显式指定来源后不再切换。
const (
	frpPkgAuto   = "auto"
	frpPkgRemote = "remote"
	frpPkgLocal  = "local"
)

// normalizePkgSource 接收 v（安装来源），返回支持的标识或校验错误，空值沿用自动选择。
func normalizePkgSource(v string) (string, error) {
	switch v = strings.TrimSpace(v); v {
	case "":
		return frpPkgAuto, nil
	case frpPkgAuto, frpPkgRemote, frpPkgLocal:
		return v, nil
	}
	return "", fmt.Errorf("未知的安装包来源: %s", v)
}

// prepareFrpPackage 接收 ctx（任务上下文）、client（目标连接）、bin、version、source、goos（组件、版本、来源和平台字符串）、render（脚本渲染器）和 emit（日志回调）。
// 返回安装脚本、可重复调用的清理函数及平台识别、下载或上传错误。仅本次上传的目录由本次任务清理。
func (m *Module) prepareFrpPackage(ctx context.Context, client *sshkit.Client, bin, version, source, goos string, render func(version string) string, emit func(string)) (string, func(), error) {
	// 未上传时的清理函数无参数、无返回值且不会执行远端命令。
	noop := func() {}
	if source == frpPkgRemote {
		return render(version), noop, nil
	}
	out, err := client.Run(fmt.Sprintf(`uname -m; %s --version 2>/dev/null || true`, sshkit.ShellQuote("/usr/local/bin/"+bin)))
	if err != nil {
		return "", noop, fmt.Errorf("读取目标机器信息失败: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	arch := frpkit.LinuxArch(lines[0])
	if arch == "" {
		return "", noop, fmt.Errorf("不支持的 CPU 架构: %s", strings.TrimSpace(lines[0]))
	}
	cur := ""
	if len(lines) > 1 {
		cur = strings.TrimSpace(lines[1])
	}

	fetcher := m.releases
	if version == "latest" {
		if v := fetcher.Latest(ctx); v != "" {
			version = v
		} else {
			version = frpkit.FallbackVersion
			emit("[安装包] 无法查询最新版本，使用 " + version)
		}
	}
	if cur == version {
		return render(version), noop, nil // 版本相同时脚本跳过下载
	}
	if goos == "darwin" && arch != "amd64" && arch != "arm64" {
		return "", noop, fmt.Errorf("frp 没有 macOS %s 版本", arch)
	}
	name := fmt.Sprintf("frp_%s_%s_%s", version, goos, arch)
	if source == frpPkgAuto {
		url := fmt.Sprintf("https://github.com/fatedier/frp/releases/download/v%s/%s.tar.gz", version, name)
		// 字节范围请求只判断可达性，连接最多十秒，全程最多二十五秒，失败后改由本机下载。
		probe := fmt.Sprintf(`curl -fsSL -r 0-0 --connect-timeout 10 --max-time 25 -o /dev/null %s && echo ok || echo fail`, sshkit.ShellQuote(url))
		if res, _ := client.Run(probe); strings.TrimSpace(res) == "ok" {
			emit("[安装包] 目标机器可以访问 GitHub，直接在目标机器下载")
			return render(version), noop, nil
		}
		emit("[安装包] 目标机器无法访问 GitHub（或缺少 curl），改为在 Dashbord 所在机器下载后上传")
	}

	pkg, err := fetcher.Fetch(ctx, version, goos, arch, emit)
	if err != nil {
		return "", noop, err
	}
	stage := "/tmp/dashbord-frp-" + uuid.NewString()[:8]
	remote := path.Join(stage, pkg.Name+".tar.gz")
	// 清理函数无参数或返回值。断线时忽略清理失败，避免覆盖安装本身的错误。
	cleanup := func() { _, _ = client.Run("rm -rf " + sshkit.ShellQuote(stage)) }
	emit("[上传] 上传安装包到目标机器 " + remote)
	last := -1
	// 进度回调接收已传及总字节数，无返回值。大小未知时不估算比例，每四分之一报告一次以限制日志量。
	err = client.UploadFile(ctx, pkg.Path, remote, func(sent, total int64) {
		if total <= 0 {
			return
		}
		if pct := int(sent * 100 / total); pct >= last+25 || pct == 100 {
			last = pct
			emit(fmt.Sprintf("[上传] %d%%（%.1f / %.1f MB）", pct, float64(sent)/(1<<20), float64(total)/(1<<20)))
		}
	})
	if err != nil {
		cleanup()
		return "", noop, fmt.Errorf("上传安装包失败: %w", err)
	}
	return frpkit.WithUploadedPackage(render(version), remote, version, pkg.SHA256), cleanup, nil
}
