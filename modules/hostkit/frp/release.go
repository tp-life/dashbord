package frp

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var releaseTagRe = regexp.MustCompile(`^v?(\d+\.\d+\.\d+)$`)

// ReleaseFetcher downloads official frp release archives on the Dashbord machine, so hosts that
// cannot reach GitHub can still be installed (the archive is then uploaded over SSH).
type ReleaseFetcher struct {
	HTTP     *http.Client
	CacheDir string // archives are kept here and reused
	BaseURL  string // release download base; empty = GitHub
	APIURL   string // latest-release API; empty = GitHub
}

// Package is a downloaded release archive.
type Package struct {
	Version string
	Name    string // frp_<ver>_<os>_<arch>; the archive holds <Name>/frps and <Name>/frpc
	Path    string // local .tar.gz
	SHA256  string
	// Verified is false when the release offered no checksum file to compare against.
	Verified bool
}

func (f *ReleaseFetcher) client() *http.Client {
	if f.HTTP != nil {
		return f.HTTP
	}
	return &http.Client{Timeout: 10 * time.Minute}
}

// Latest resolves the newest release version ("" when it cannot be queried).
func (f *ReleaseFetcher) Latest(ctx context.Context) string {
	api := f.APIURL
	if api == "" {
		api = releaseAPI
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := f.client().Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var rel struct {
		Tag string `json:"tag_name"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&rel) != nil {
		return ""
	}
	if m := releaseTagRe.FindStringSubmatch(rel.Tag); m != nil {
		return m[1]
	}
	return ""
}

// Fetch returns the archive for version/os/arch, downloading it unless a verified copy is cached.
func (f *ReleaseFetcher) Fetch(ctx context.Context, version, goos, goarch string, emit func(string)) (*Package, error) {
	if !releaseTagRe.MatchString(version) || strings.HasPrefix(version, "v") {
		return nil, fmt.Errorf("版本号格式不正确: %s", version)
	}
	switch goarch {
	case "amd64", "arm64", "arm", "386":
	default:
		return nil, fmt.Errorf("不支持的 CPU 架构: %s", goarch)
	}
	if goos != "linux" && goos != "darwin" {
		return nil, fmt.Errorf("不支持的系统: %s", goos)
	}
	base := f.BaseURL
	if base == "" {
		base = releaseBaseURL
	}
	pkg := &Package{Version: version, Name: fmt.Sprintf("frp_%s_%s_%s", version, goos, goarch)}
	file := pkg.Name + ".tar.gz"
	dir := f.CacheDir
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "dashbord-frp")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	pkg.Path = filepath.Join(dir, file)

	want, sumErr := f.checksum(ctx, fmt.Sprintf("%s/v%s/frp_sha256_checksums.txt", base, version), file)
	if sumErr != nil {
		emit("[下载] 未能获取官方校验文件（" + sumErr.Error() + "），将只依赖 HTTPS 传输")
	}
	if got, err := fileSHA256(pkg.Path); err == nil && want != "" && got == want {
		emit("[下载] 使用已缓存的 " + file + "（SHA-256 校验通过）")
		pkg.SHA256, pkg.Verified = got, true
		return pkg, nil
	}

	url := fmt.Sprintf("%s/v%s/%s", base, version, file)
	emit("[下载] 在 Dashbord 所在机器下载 " + url)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := f.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("本机下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("本机下载失败: HTTP %d（%s）", resp.StatusCode, url)
	}
	tmp, err := os.CreateTemp(dir, file+".part-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, 200<<20))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, fmt.Errorf("本机下载失败: %w", err)
	}
	pkg.SHA256 = hex.EncodeToString(h.Sum(nil))
	if want != "" {
		if pkg.SHA256 != want {
			return nil, fmt.Errorf("安装包 SHA-256 与官方校验值不一致（下载到 %s，应为 %s），已丢弃", pkg.SHA256, want)
		}
		pkg.Verified = true
	}
	if err := os.Rename(tmp.Name(), pkg.Path); err != nil {
		return nil, err
	}
	note := "未校验"
	if pkg.Verified {
		note = "SHA-256 校验通过"
	}
	emit(fmt.Sprintf("[下载] 已下载 %s（%.1f MB，%s）", file, float64(n)/(1<<20), note))
	return pkg, nil
}

// checksum reads the release's checksum list and returns the entry for file.
func (f *ReleaseFetcher) checksum(ctx context.Context, url, file string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := f.client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	sc := bufio.NewScanner(io.LimitReader(resp.Body, 1<<20))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == file && len(fields[0]) == 64 {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", errors.New("校验文件中没有 " + file)
}

func fileSHA256(p string) (string, error) {
	fh, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer fh.Close()
	h := sha256.New()
	if _, err := io.Copy(h, fh); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// LinuxArch maps `uname -m` to frp's release arch name ("" = unsupported).
func LinuxArch(uname string) string {
	switch strings.TrimSpace(uname) {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	case "armv7l", "armv6l":
		return "arm"
	case "i386", "i686":
		return "386"
	}
	return ""
}

// WithUploadedPackage makes an install script use an archive already uploaded to the host
// (checked against sha256) instead of downloading it there.
func WithUploadedPackage(script, remotePath, version, sha string) string {
	return fmt.Sprintf("DASHBORD_PKG=%s\nDASHBORD_PKG_VER=%s\nDASHBORD_PKG_SHA=%s\n", shq(remotePath), shq(version), shq(sha)) + script
}

// shq single-quotes a value for POSIX shells.
func shq(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }
