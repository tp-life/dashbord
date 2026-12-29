package localmodels

import (
	"archive/zip"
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
	"strings"
	"time"
)

// progressFunc 报告阶段、说明、整数百分比和字节计数，不返回错误。
type progressFunc func(stage, message string, percent int, downloaded, total int64)

// pypiReleaseResp 只解析筛选运行库包及验证摘要所需的元数据。
type pypiReleaseResp struct {
	Info struct {
		Version string `json:"version"`
	} `json:"info"`
	URLs []struct {
		Filename string `json:"filename"`
		URL      string `json:"url"`
		Size     int64  `json:"size"`
		Digests  struct {
			SHA256 string `json:"sha256"`
		} `json:"digests"`
	} `json:"urls"`
}

// hfModelInfoResp 只保留不可变的模型提交标识。
type hfModelInfoResp struct {
	SHA string `json:"sha"`
}

// hfBaseEndpoint 无参数，返回管理员配置的可信模型源地址，未指定时使用官方地址，无错误。
func hfBaseEndpoint() string {
	if ep := strings.TrimRight(strings.TrimSpace(os.Getenv("HF_ENDPOINT")), "/"); ep != "" {
		return ep
	}
	return "https://huggingface.co"
}

// pypiJSONURL 接收字符串版本 version，返回运行库元数据地址，空版本查询最新发布，无错误。
func pypiJSONURL(version string) string {
	if ep := strings.TrimRight(strings.TrimSpace(os.Getenv("DASHBORD_NEUTTS_PYPI_BASE")), "/"); ep != "" {
		if version != "" {
			return fmt.Sprintf("%s/%s/%s/json", ep, DefaultPyPIPackage, version)
		}
		return fmt.Sprintf("%s/%s/json", ep, DefaultPyPIPackage)
	}
	if version != "" {
		return fmt.Sprintf("https://pypi.org/pypi/%s/%s/json", DefaultPyPIPackage, version)
	}
	return fmt.Sprintf("https://pypi.org/pypi/%s/json", DefaultPyPIPackage)
}

// resolvePyPIWheel 用上下文 ctx、客户端 hc 和字符串版本及平台标签筛选安装包，返回版本、文件名、地址、摘要、长度或请求与格式错误。
func resolvePyPIWheel(ctx context.Context, hc *http.Client, version, wheelTag string) (resolvedVer, filename, downloadURL, sha256Hex string, size int64, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pypiJSONURL(version), nil)
	if err != nil {
		return "", "", "", "", 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "dashbord-localmodels")
	resp, err := hc.Do(req)
	if err != nil {
		return "", "", "", "", 0, fmt.Errorf("查询 PyPI 运行库版本失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", "", "", 0, fmt.Errorf("PyPI 返回状态码 %d", resp.StatusCode)
	}
	var parsed pypiReleaseResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&parsed); err != nil {
		return "", "", "", "", 0, fmt.Errorf("解析 PyPI 元数据失败: %w", err)
	}
	if _, ok := runtimeVersion(parsed.Info.Version); !ok || (version != "" && version != parsed.Info.Version) {
		return "", "", "", "", 0, errors.New("运行库版本无效或与请求不一致")
	}
	for _, u := range parsed.URLs {
		if strings.HasSuffix(u.Filename, ".whl") && strings.Contains(u.Filename, wheelTag) {
			return parsed.Info.Version, u.Filename, u.URL, u.Digests.SHA256, u.Size, nil
		}
	}
	return "", "", "", "", 0, fmt.Errorf("PyPI neutts %s 未提供适配当前平台（%s）的预编译运行库", parsed.Info.Version, wheelTag)
}

// queryLatestHFRevision 用上下文 ctx、客户端 hc、仓库和可选令牌字符串查询提交，返回固定提交标识或网络及版本错误。
func queryLatestHFRevision(ctx context.Context, hc *http.Client, repo, token string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hfBaseEndpoint()+"/api/models/"+repo, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "dashbord-localmodels")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("查询 Hugging Face 模型版本失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Hugging Face API 返回 HTTP %d", resp.StatusCode)
	}
	var info hfModelInfoResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&info); err != nil {
		return "", err
	}
	if len(info.SHA) != 40 || !isHexString(info.SHA) {
		return "", errors.New("无法确认模型发布版本")
	}
	return info.SHA, nil
}

// installRuntimeFromPyPI 根据上下文 ctx、客户端 hc、目标目录和版本字符串、平台 plat 及回调 report 安装运行库。返回实际版本或网络、摘要、解压错误。
func installRuntimeFromPyPI(ctx context.Context, hc *http.Client, runtimesDir, requestedVersion string, plat PlatformSupport, report progressFunc) (string, error) {
	report("downloading_runtime", "正在查询 NeuTTS 原生运行库版本…", 3, 0, 0)
	ver, filename, dlURL, wantSHA, totalSize, err := resolvePyPIWheel(ctx, hc, requestedVersion, plat.WheelTag)
	if err != nil {
		return "", err
	}
	targetDir := filepath.Join(runtimesDir, ver)
	if runtimeDirValid(targetDir, plat.LibName) {
		report("downloading_runtime", fmt.Sprintf("原生运行库 %s 已就绪", ver), 25, totalSize, totalSize)
		return ver, nil
	}

	if err := os.MkdirAll(runtimesDir, 0o755); err != nil {
		return "", err
	}
	tmpWhl, err := os.CreateTemp(runtimesDir, ".neutts-*.whl")
	if err != nil {
		return "", err
	}
	tmpWhlPath := tmpWhl.Name()
	_ = tmpWhl.Close()
	defer os.Remove(tmpWhlPath)

	gotSHA, err := downloadFileWithProgress(ctx, hc, dlURL, "", tmpWhlPath, func(dl, tot int64) {
		if tot <= 0 {
			tot = totalSize
		}
		pct := 5
		if tot > 0 {
			pct = 5 + int(dl*17/tot)
		}
		report("downloading_runtime", fmt.Sprintf("正在下载原生运行库 %s（%s）…", ver, filename), pct, dl, tot)
	})
	if err != nil {
		return "", fmt.Errorf("下载运行库失败: %w", err)
	}
	if len(wantSHA) != 64 || !isHexString(wantSHA) {
		return "", errors.New("运行库缺少有效的校验摘要")
	}
	if !strings.EqualFold(gotSHA, wantSHA) {
		return "", fmt.Errorf("运行库校验失败：期望 SHA-256 %s，实际 %s", wantSHA[:12], gotSHA[:12])
	}

	report("extracting_runtime", "正在校验并解压原生运行库与内置音色…", 23, totalSize, totalSize)
	if err := extractWheelRuntime(tmpWhlPath, targetDir, plat.LibName); err != nil {
		return "", err
	}
	report("extracting_runtime", fmt.Sprintf("原生运行库 %s 安装完成", ver), 28, totalSize, totalSize)
	return ver, nil
}

// extractWheelRuntime 从安装包路径 wheelPath 提取指定库 libName 和数据至 targetDir，三个参数均为字符串，返回越界、解压或落盘错误。
func extractWheelRuntime(wheelPath, targetDir, libName string) error {
	zr, err := zip.OpenReader(wheelPath)
	if err != nil {
		return fmt.Errorf("打开运行库安装包失败: %w", err)
	}
	defer zr.Close()

	parent := filepath.Dir(targetDir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	stageDir, err := os.MkdirTemp(parent, ".stage-runtime-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)

	var extractedLib bool
	for _, f := range zr.File {
		name := filepath.ToSlash(strings.TrimPrefix(f.Name, "./"))
		if !strings.HasPrefix(name, "neutts/") {
			continue
		}
		rel := strings.TrimPrefix(name, "neutts/")
		if rel == "" || strings.HasSuffix(rel, "/") {
			continue
		}
		keep := rel == libName ||
			strings.HasPrefix(rel, "neutts-data/") ||
			strings.HasPrefix(rel, "voices/")
		if !keep {
			continue
		}
		cleanRel := filepath.Clean(filepath.FromSlash(rel))
		if strings.HasPrefix(cleanRel, "..") || filepath.IsAbs(cleanRel) {
			return fmt.Errorf("运行库安装包包含非法路径: %s", f.Name)
		}
		dst := filepath.Join(stageDir, cleanRel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := extractZipFile(f, dst, rel == libName); err != nil {
			return err
		}
		if rel == libName {
			extractedLib = true
		}
	}
	if !extractedLib || !runtimeDirValid(stageDir, libName) {
		return fmt.Errorf("运行库安装包中缺少 %s、语音前端数据或音色文件", libName)
	}
	_ = os.RemoveAll(targetDir)
	if err := os.Rename(stageDir, targetDir); err != nil {
		return fmt.Errorf("激活运行库目录失败: %w", err)
	}
	return nil
}

// extractZipFile 将压缩条目 f 写入路径字符串 dst，execPerm 指示是否可执行。返回打开、复制或关闭错误。
func extractZipFile(f *zip.File, dst string, execPerm bool) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	mode := os.FileMode(0o644)
	if execPerm {
		mode = 0o755
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, rc)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

// installWeightsOnline 通过 ctx、客户端 hc、目标目录、仓库、提交、令牌、版本字符串及回调 report 下载文件。返回验证清单或网络、摘要及磁盘错误。
func installWeightsOnline(ctx context.Context, hc *http.Client, modelDir, repo, revision, token, runtimeVer string, report progressFunc) (*InstalledManifest, error) {
	if revision == "" {
		revision = DefaultModelRevision
	}
	if token == "" {
		token = readLocalHFToken()
	}
	want, err := expectedHashes(ctx, hc, repo, revision, token)
	if err != nil {
		return nil, err
	}
	parent := filepath.Dir(modelDir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	stageDir, err := os.MkdirTemp(parent, ".stage-weights-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stageDir)

	files := []struct {
		name     string
		required bool
		weight   int
	}{
		{configFile, true, 2},
		{licenseFile, false, 2},
		{decoderFile, true, 16},
		{backboneFile, true, 48},
	}

	checksums := map[string]string{}
	var totalBytes int64
	basePct := 30

	for _, f := range files {
		dlURL := fmt.Sprintf("%s/%s/resolve/%s/%s", hfBaseEndpoint(), repo, revision, f.name)
		dst := filepath.Join(stageDir, f.name)
		sha, err := downloadFileWithProgress(ctx, hc, dlURL, token, dst, func(dl, tot int64) {
			pct := basePct
			if tot > 0 {
				pct = basePct + int(dl*int64(f.weight)/tot)
			}
			report("downloading_weights", fmt.Sprintf("正在下载模型文件 %s…", f.name), pct, dl, tot)
		})
		if err != nil {
			if !f.required && errors.Is(err, errHTTPNotFound) {
				basePct += f.weight
				continue
			}
			return nil, err
		}
		st, statErr := os.Stat(dst)
		if statErr != nil || st.Size() == 0 {
			return nil, fmt.Errorf("模型文件 %s 下载不完整", f.name)
		}
		checksums[f.name] = sha
		totalBytes += st.Size()
		basePct += f.weight
	}

	report("verifying", "正在校验模型权重并写入清单…", 95, totalBytes, totalBytes)
	if err := verifyWeights(checksums, want); err != nil {
		return nil, err
	}
	manifest := &InstalledManifest{
		ModelID:        ModelIDNeuTTSMini1,
		Repo:           repo,
		Revision:       revision,
		RuntimeVersion: runtimeVer,
		Source:         "online",
		InstalledAt:    time.Now().UTC(),
		UpdatedAt:      time.Now().UTC(),
		TotalBytes:     totalBytes,
		FilesSHA256:    checksums,
	}
	if err := writeManifestAtomic(stageDir, manifest); err != nil {
		return nil, err
	}
	if err := swapDir(stageDir, modelDir); err != nil {
		return nil, err
	}
	return manifest, nil
}

// copyWeightsFromLocalDir 根据 ctx、源目录、目标目录、来源标签、运行库版本字符串及进度回调复制文件。返回清单或取消、校验、读写错误。
func copyWeightsFromLocalDir(ctx context.Context, srcDir, modelDir, sourceLabel, runtimeVer string, report progressFunc) (*InstalledManifest, error) {
	if !hasModelWeights(srcDir) {
		return nil, fmt.Errorf("目录 %s 中未找到完整的 NeuTTS Mini 1 模型文件（需要 %s、%s、%s）", srcDir, configFile, backboneFile, decoderFile)
	}
	parent := filepath.Dir(modelDir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	stageDir, err := os.MkdirTemp(parent, ".stage-import-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stageDir)

	names := []string{configFile, licenseFile, decoderFile, backboneFile}
	checksums := map[string]string{}
	var totalBytes int64
	for i, name := range names {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		src := filepath.Join(srcDir, name)
		st, err := os.Stat(src)
		if err != nil {
			if name == licenseFile {
				continue
			}
			return nil, fmt.Errorf("缺少模型文件 %s: %w", name, err)
		}
		pct := 35 + i*14
		report("downloading_weights", fmt.Sprintf("正在导入本地模型文件 %s…", name), pct, 0, st.Size())
		sha, n, err := copyFileWithSHA256(src, filepath.Join(stageDir, name))
		if err != nil {
			return nil, fmt.Errorf("复制模型文件 %s 失败: %w", name, err)
		}
		checksums[name] = sha
		totalBytes += n
	}

	rev := DefaultModelRevision
	want := pinnedHashes()
	// 离线目录不能自带自己的信任根。只有复用受管且已校验过的旧版本时才读取其本机清单。
	if sourceLabel == "reuse" {
		previous, err := readManifest(srcDir)
		if err != nil {
			return nil, err
		}
		rev = previous.Revision
		if rev != DefaultModelRevision {
			want = previous.FilesSHA256
		}
	}
	report("verifying", "正在比对模型权重摘要…", 92, totalBytes, totalBytes)
	if err := verifyWeights(checksums, want); err != nil {
		return nil, err
	}
	manifest := &InstalledManifest{
		ModelID:        ModelIDNeuTTSMini1,
		Repo:           DefaultHFRepo,
		Revision:       rev,
		RuntimeVersion: runtimeVer,
		Source:         sourceLabel,
		InstalledAt:    time.Now().UTC(),
		UpdatedAt:      time.Now().UTC(),
		TotalBytes:     totalBytes,
		FilesSHA256:    checksums,
	}
	if err := writeManifestAtomic(stageDir, manifest); err != nil {
		return nil, err
	}
	if err := swapDir(stageDir, modelDir); err != nil {
		return nil, err
	}
	return manifest, nil
}

// importRuntimeFromLocal 接收源路径、目标目录和版本字符串及平台 plat，返回导入版本或文件布局、读写错误。
func importRuntimeFromLocal(srcPath, runtimesDir, version string, plat PlatformSupport) (string, error) {
	if version == "" {
		version = DefaultRuntimeVersion
	}
	targetDir := filepath.Join(runtimesDir, version)
	st, err := os.Stat(srcPath)
	if err != nil {
		return "", fmt.Errorf("读取本地运行库路径失败: %w", err)
	}
	if !st.IsDir() {
		if strings.HasSuffix(strings.ToLower(srcPath), ".whl") || strings.HasSuffix(strings.ToLower(srcPath), ".zip") {
			if err := extractWheelRuntime(srcPath, targetDir, plat.LibName); err != nil {
				return "", err
			}
			return version, nil
		}
		return "", errors.New("本地运行库路径需为 .whl 安装包或包含 libneutts 的目录")
	}
	if !runtimeDirValid(srcPath, plat.LibName) {
		return "", fmt.Errorf("目录 %s 缺少 %s、neutts-data 或 voices", srcPath, plat.LibName)
	}
	if err := os.MkdirAll(runtimesDir, 0o755); err != nil {
		return "", err
	}
	stageDir, err := os.MkdirTemp(runtimesDir, ".stage-local-rt-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stageDir)

	// 仅复制运行所需文件，避免将整个 Python 环境或与模型无关的资料带入版本目录。
	for _, name := range []string{plat.LibName, "neutts-data", "voices"} {
		if err := copyDirRecursive(filepath.Join(srcPath, name), filepath.Join(stageDir, name)); err != nil {
			return "", err
		}
	}
	if err := swapDir(stageDir, targetDir); err != nil {
		return "", err
	}
	return version, nil
}

var errHTTPNotFound = errors.New("not found")

// downloadFileWithProgress 根据上下文 ctx、客户端 hc、地址、令牌、路径字符串和回调分段写盘，返回摘要或授权、网络、文件错误。
func downloadFileWithProgress(ctx context.Context, hc *http.Client, rawURL, bearerToken, dstPath string, onProgress func(downloaded, total int64)) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "dashbord-localmodels")
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			if strings.Contains(rawURL, "huggingface") || strings.Contains(rawURL, DefaultHFRepo) {
				if bearerToken == "" {
					return "", errors.New("下载 NeuTTS Mini 1 权重需要先在 Hugging Face 接受模型许可协议，并提供具备 Read 权限的 Hugging Face Token")
				}
				return "", errors.New("Hugging Face Token 无权访问 neuphonic/neutts-mini-1：请确认该账号已在模型页面接受协议，且 Token 具备 Read 权限")
			}
			return "", fmt.Errorf("下载地址拒绝访问（HTTP %d）", resp.StatusCode)
		case http.StatusNotFound:
			return "", errHTTPNotFound
		default:
			return "", fmt.Errorf("下载失败（HTTP %d）", resp.StatusCode)
		}
	}

	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return "", err
	}
	defer out.Close()

	hasher := sha256.New()
	buf := make([]byte, 64<<10)
	var downloaded int64
	total := resp.ContentLength
	lastReport := time.Time{}

	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				return "", werr
			}
			_, _ = hasher.Write(buf[:n])
			downloaded += int64(n)
			if onProgress != nil && (time.Since(lastReport) >= 150*time.Millisecond || rerr == io.EOF) {
				onProgress(downloaded, total)
				lastReport = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", rerr
		}
	}
	if err := out.Close(); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// copyFileWithSHA256 复制源路径 src 到目标路径 dst，均为字符串。返回摘要、字节数和读写错误。
func copyFileWithSHA256(src, dst string) (string, int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return "", 0, err
	}
	hasher := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, hasher), in)
	closeErr := out.Close()
	if copyErr != nil {
		return "", 0, copyErr
	}
	if closeErr != nil {
		return "", 0, closeErr
	}
	return hex.EncodeToString(hasher.Sum(nil)), n, nil
}

// copyDirRecursive 接收源和目标路径字符串，递归复制运行库内容，返回遍历、链接或文件错误。
func copyDirRecursive(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("运行库不能包含外部链接：%s", rel)
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			return err
		}
		_, cerr := io.Copy(out, in)
		if closeErr := out.Close(); cerr == nil {
			cerr = closeErr
		}
		return cerr
	})
}

// writeManifestAtomic 把清单 m 写到未发布目录 dir，返回编码或写入错误。目录由调用方统一切换。
func writeManifestAtomic(dir string, m *InstalledManifest) error {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644)
}

// readManifest 读取路径字符串 dir 下的版本清单，返回清单或读取、解析错误。
func readManifest(dir string) (*InstalledManifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	var m InstalledManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// swapDir 将临时目录 stageDir 改名为 targetDir，均为字符串。返回改名错误，目标存在时先保留临时备份。
func swapDir(stageDir, targetDir string) error {
	backupDir := targetDir + ".old"
	_ = os.RemoveAll(backupDir)
	hadOld := false
	if _, err := os.Stat(targetDir); err == nil {
		if err := os.Rename(targetDir, backupDir); err != nil {
			return fmt.Errorf("替换目录失败: %w", err)
		}
		hadOld = true
	}
	if err := os.Rename(stageDir, targetDir); err != nil {
		if hadOld {
			_ = os.Rename(backupDir, targetDir)
		}
		return fmt.Errorf("写入目标目录失败: %w", err)
	}
	if hadOld {
		_ = os.RemoveAll(backupDir)
	}
	return nil
}

// runtimeDirValid 检查目录与库文件名字符串 dir、libName，返回布局是否可用，访问错误返回假。
func runtimeDirValid(dir, libName string) bool {
	if dir == "" || libName == "" {
		return false
	}
	if st, err := os.Stat(filepath.Join(dir, libName)); err != nil || st.IsDir() || st.Size() == 0 {
		return false
	}
	if st, err := os.Stat(filepath.Join(dir, "neutts-data")); err != nil || !st.IsDir() {
		return false
	}
	if st, err := os.Stat(filepath.Join(dir, "voices", "voices.json")); err != nil || st.IsDir() || st.Size() == 0 {
		return false
	}
	return true
}

// isHexString 检查字符串 s 是否为非空十六进制，返回布尔值，无错误。
func isHexString(s string) bool {
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return s != ""
}
