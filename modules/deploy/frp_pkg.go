package deploy

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/tp-life/dashbord/modules/hostkit/frp"
	"github.com/tp-life/dashbord/modules/hostkit/sshkit"
)

// Where an frps / frpc install gets the release archive from.
const (
	frpPkgAuto   = "auto"   // the host downloads it; if it cannot reach GitHub, Dashbord uploads it
	frpPkgRemote = "remote" // the host downloads it
	frpPkgLocal  = "local"  // Dashbord downloads it and uploads it over SSH
)

func normalizePkgSource(v string) (string, error) {
	switch v = strings.TrimSpace(v); v {
	case "":
		return frpPkgAuto, nil
	case frpPkgAuto, frpPkgRemote, frpPkgLocal:
		return v, nil
	}
	return "", fmt.Errorf("未知的安装包来源: %s", v)
}

func frpFetcher() *frp.ReleaseFetcher {
	dir := filepath.Join(os.TempDir(), "dashbord-frp")
	if c, err := os.UserCacheDir(); err == nil {
		dir = filepath.Join(c, "dashbord", "frp")
	}
	return &frp.ReleaseFetcher{CacheDir: dir}
}

// prepareFrpPackage decides where the frp archive comes from and returns the install script to
// run (render receives the concrete version) plus a cleanup for anything uploaded. goos is the
// release's system: linux or darwin.
func (s *Server) prepareFrpPackage(ctx context.Context, client *sshkit.Client, bin, version, source, goos string, render func(version string) string, emit func(string)) (string, func(), error) {
	noop := func() {}
	if source == frpPkgRemote {
		return render(version), noop, nil
	}
	out, err := client.Run(fmt.Sprintf(`uname -m; %s --version 2>/dev/null || true`, sshkit.ShellQuote("/usr/local/bin/"+bin)))
	if err != nil {
		return "", noop, fmt.Errorf("读取目标机器信息失败: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	arch := frp.LinuxArch(lines[0])
	if arch == "" {
		return "", noop, fmt.Errorf("不支持的 CPU 架构: %s", strings.TrimSpace(lines[0]))
	}
	cur := ""
	if len(lines) > 1 {
		cur = strings.TrimSpace(lines[1])
	}

	fetcher := frpFetcher()
	if version == "latest" {
		if v := fetcher.Latest(ctx); v != "" {
			version = v
		} else {
			version = frp.FallbackVersion
			emit("[安装包] 无法查询最新版本，使用 " + version)
		}
	}
	if cur == version {
		return render(version), noop, nil // the script skips the download
	}
	if goos == "darwin" && arch != "amd64" && arch != "arm64" {
		return "", noop, fmt.Errorf("frp 没有 macOS %s 版本", arch)
	}
	name := fmt.Sprintf("frp_%s_%s_%s", version, goos, arch)
	if source == frpPkgAuto {
		url := fmt.Sprintf("https://github.com/fatedier/frp/releases/download/v%s/%s.tar.gz", version, name)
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
	cleanup := func() { _, _ = client.Run("rm -rf " + sshkit.ShellQuote(stage)) }
	emit("[上传] 上传安装包到目标机器 " + remote)
	last := -1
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
	return frp.WithUploadedPackage(render(version), remote, version, pkg.SHA256), cleanup, nil
}
