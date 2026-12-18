package deployer

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"dashbord/internal/sshkit"
	"dashbord/internal/store"
)

func shortRandomHex() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func manifestSHA256(fp string) string {
	fp = strings.TrimSpace(fp)
	if fp == "" {
		return ""
	}
	if idx := strings.IndexByte(fp, ':'); idx > 0 {
		return strings.ToLower(strings.TrimSpace(fp[:idx]))
	}
	return strings.ToLower(fp)
}

func readTargetManifest(client sshkit.Target, depDir, manifestPath string) map[string]string {
	out := map[string]string{}
	raw, err := client.ReadRemoteFile(manifestPath)
	if err != nil || strings.TrimSpace(raw) == "" {
		if fallback, fErr := runDirScript(client, depDir, "cat "+sshkit.ShellQuote(manifestPath)+" 2>/dev/null || true"); fErr == nil {
			raw = fallback
		}
	}
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func isRegenerableRuntimeSegment(seg string) bool {
	switch seg {
	case ".git", "node_modules", ".venv", "venv", "__pycache__":
		return true
	default:
		return false
	}
}

func shouldSkipRuntimePreserve(relPath string, sharedDirs []string, configFiles []store.ConfigFile) bool {
	clean := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/")), "/")
	if clean == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return true
	}
	if clean == ".manifest.json" || clean == ".env" || path.Base(clean) == ".DS_Store" {
		return true
	}
	for _, seg := range strings.Split(clean, "/") {
		if isRegenerableRuntimeSegment(seg) {
			return true
		}
	}
	for _, cf := range configFiles {
		cfRel := strings.TrimPrefix(path.Clean("/"+strings.TrimSpace(cf.Path)), "/")
		if cfRel != "" && cfRel != "." && clean == cfRel {
			return true
		}
	}
	for _, sd := range store.NormalizeSharedDirs(sharedDirs) {
		if clean == sd || strings.HasPrefix(clean, sd+"/") {
			return true
		}
	}
	return false
}

// preserveRuntimeFiles inspects <depDir>/current before switching `current` to targetReleaseDir and
// carries forward files generated or modified at runtime (e.g. uploads/, SQLite databases, runtime state)
// so re-deployments, rollbacks, and old-release pruning never delete or overwrite runtime user data.
//
// Classification rules for each regular file `rel` inside <depDir>/current:
//  1. When prevManifest (current/.manifest.json) is non-empty:
//     - `!inPrev`: file was NOT part of the previous build artifact -> created at runtime -> preserve!
//     - `inPrev` and (`!inNext` or `sha256(next) == sha256(prev)`): if live file hash on target differs
//     from `sha256(prev)`, the running service modified this file at runtime -> preserve!
//     (Untouched old build files with `liveHash == prevHash` that were removed in `next` are NOT copied,
//     so deleted code/static assets are cleanly garbage-collected.)
//  2. When prevManifest is empty (legacy directory without .manifest.json):
//     - `!inNext`: preserve any pre-existing file not present in the new build manifest.
func (e *Engine) preserveRuntimeFiles(
	ctx context.Context,
	client sshkit.Target,
	dep *store.Deployment,
	prevManifest map[string]string,
	nextManifest map[string]string,
	targetReleaseDir string,
	emit func(stage, format string, args ...any),
) error {
	if dep == nil || dep.ProcessMode == "legacy" {
		return nil
	}
	depDir := dep.EffectiveRemoteDir()
	if client.IsLocal() && sshkit.IsLocalPathUserWritable(depDir) {
		return preserveRuntimeFilesLocal(dep, prevManifest, nextManifest, targetReleaseDir, emit)
	}
	return preserveRuntimeFilesRemote(ctx, client, dep, prevManifest, nextManifest, targetReleaseDir, emit)
}

func preserveRuntimeFilesLocal(
	dep *store.Deployment,
	prevManifest map[string]string,
	nextManifest map[string]string,
	targetReleaseDir string,
	emit func(stage, format string, args ...any),
) error {
	depDir := dep.EffectiveRemoteDir()
	currentLink := filepath.FromSlash(path.Join(depDir, "current"))
	resolvedCur, err := filepath.EvalSymlinks(currentLink)
	if err != nil {
		return nil // First deploy: current does not exist yet
	}
	curInfo, err := os.Stat(resolvedCur)
	if err != nil || !curInfo.IsDir() {
		return nil
	}

	dstRoot := filepath.FromSlash(targetReleaseDir)
	if resolvedDst, err := filepath.EvalSymlinks(dstRoot); err == nil {
		if filepath.Clean(resolvedCur) == filepath.Clean(resolvedDst) {
			return nil
		}
	} else if filepath.Clean(resolvedCur) == filepath.Clean(dstRoot) {
		return nil
	}

	normShared := store.NormalizeSharedDirs(dep.SharedDirs)
	preserved := make([]string, 0)

	walkErr := filepath.WalkDir(resolvedCur, func(fullPath string, d os.DirEntry, wErr error) error {
		if wErr != nil {
			return nil
		}
		rel, err := filepath.Rel(resolvedCur, fullPath)
		if err != nil || rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if d.IsDir() {
			if isRegenerableRuntimeSegment(d.Name()) {
				return filepath.SkipDir
			}
			for _, sd := range normShared {
				if relSlash == sd || strings.HasPrefix(relSlash, sd+"/") {
					return filepath.SkipDir
				}
			}
			return nil
		}
		// Never follow symlinks inside current/ (shared config/dir symlinks are re-created by syncSharedConfigs)
		if !d.Type().IsRegular() {
			return nil
		}
		if shouldSkipRuntimePreserve(relSlash, normShared, dep.ConfigFiles) {
			return nil
		}

		prevFP, inPrev := prevManifest[relSlash]
		nextFP, inNext := nextManifest[relSlash]
		keep := false

		if len(prevManifest) > 0 {
			if !inPrev {
				keep = true
			} else {
				prevHash := manifestSHA256(prevFP)
				nextHash := manifestSHA256(nextFP)
				if prevHash != "" && (!inNext || nextHash == prevHash) {
					if liveHash, hErr := fileSHA256(fullPath); hErr == nil && liveHash != "" && !strings.EqualFold(liveHash, prevHash) {
						keep = true
					}
				}
			}
		} else if !inNext {
			keep = true
		}

		if !keep {
			return nil
		}

		dstFile := filepath.Join(dstRoot, filepath.FromSlash(relSlash))
		if err := linkOrCopyPreserveLocal(fullPath, dstFile); err != nil {
			return fmt.Errorf("保留运行期文件 %s 失败: %w", relSlash, err)
		}
		preserved = append(preserved, relSlash)
		return nil
	})
	if walkErr != nil {
		return walkErr
	}

	sort.Strings(preserved)
	if len(preserved) > 0 && emit != nil {
		emit("preserve", "已自动保留 %d 个运行期文件（不覆盖、不删除）：%s", len(preserved), formatFileSample(preserved, 6))
	}
	return nil
}

func linkOrCopyPreserveLocal(srcFile, dstFile string) error {
	srcInfo, err := os.Stat(srcFile)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dstFile), 0o755); err != nil {
		return err
	}
	if dstInfo, dErr := os.Lstat(dstFile); dErr == nil {
		if dstInfo.Mode()&os.ModeSymlink == 0 && os.SameFile(srcInfo, dstInfo) {
			return nil
		}
		if err := os.Remove(dstFile); err != nil {
			return err
		}
	}
	if err := os.Link(srcFile, dstFile); err == nil {
		return nil
	}
	return copyFileLocal(srcFile, dstFile)
}

func preserveRuntimeFilesRemote(
	ctx context.Context,
	client sshkit.Target,
	dep *store.Deployment,
	prevManifest map[string]string,
	nextManifest map[string]string,
	targetReleaseDir string,
	emit func(stage, format string, args ...any),
) error {
	depDir := dep.EffectiveRemoteDir()
	currentDir := path.Join(depDir, "current")

	scanScript := fmt.Sprintf(`cur=%s
rel=%s
if [ ! -d "$cur" ]; then exit 0; fi
cur_real=$(cd "$cur" 2>/dev/null && pwd -P || true)
rel_real=$(cd "$rel" 2>/dev/null && pwd -P || true)
if [ -z "$cur_real" ] || [ "$cur_real" = "$rel_real" ]; then exit 0; fi
cd "$cur_real"
find . \( -name .git -o -name node_modules -o -name .venv -o -name venv -o -name __pycache__ \) -prune \
  -o -type f ! -name .manifest.json ! -name .env ! -name .DS_Store -print | while IFS= read -r f; do
    printf '__DASHBORD_CURFILE__=%%s\n' "$f"
  done
`, sshkit.ShellQuote(currentDir), sshkit.ShellQuote(targetReleaseDir))

	scanOut, err := runDirScript(client, depDir, scanScript)
	if err != nil || strings.TrimSpace(scanOut) == "" {
		return nil
	}

	normShared := store.NormalizeSharedDirs(dep.SharedDirs)
	preserveSet := make(map[string]bool)
	hashCandidates := make([]string, 0)

	for _, line := range strings.Split(scanOut, "\n") {
		rawRel, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "__DASHBORD_CURFILE__=")
		if !ok {
			continue
		}
		rawRel = strings.TrimPrefix(rawRel, "./")
		cleanRel := strings.TrimPrefix(path.Clean("/"+rawRel), "/")
		if shouldSkipRuntimePreserve(cleanRel, normShared, dep.ConfigFiles) {
			continue
		}
		prevFP, inPrev := prevManifest[cleanRel]
		nextFP, inNext := nextManifest[cleanRel]
		if len(prevManifest) > 0 {
			if !inPrev {
				preserveSet[cleanRel] = true
			} else {
				prevHash := manifestSHA256(prevFP)
				nextHash := manifestSHA256(nextFP)
				if prevHash != "" && (!inNext || nextHash == prevHash) {
					hashCandidates = append(hashCandidates, cleanRel)
				}
			}
		} else if !inNext {
			preserveSet[cleanRel] = true
		}
	}

	if len(preserveSet) == 0 && len(hashCandidates) == 0 {
		return nil
	}

	stageDir := fmt.Sprintf("/tmp/dashbord-rt-%s", shortRandomHex())
	defer func() {
		_, _ = client.Run("rm -rf " + sshkit.ShellQuote(stageDir))
	}()

	if len(hashCandidates) > 0 {
		candLocal, err := writeTempNULList(hashCandidates)
		if err == nil {
			defer os.Remove(candLocal)
			remoteCand := path.Join(stageDir, "cand.list")
			if uErr := client.UploadFile(ctx, candLocal, remoteCand, nil); uErr == nil {
				shaScript := fmt.Sprintf(`cur=%s
cand=%s
cur_real=$(cd "$cur" 2>/dev/null && pwd -P || true)
[ -n "$cur_real" ] || exit 0
cd "$cur_real"
if command -v sha256sum >/dev/null 2>&1; then
  xargs -0 -r sha256sum < "$cand" 2>/dev/null | while IFS= read -r l; do printf '__DASHBORD_CURSHA__=%%s\n' "$l"; done
elif command -v shasum >/dev/null 2>&1; then
  xargs -0 -r shasum -a 256 < "$cand" 2>/dev/null | while IFS= read -r l; do printf '__DASHBORD_CURSHA__=%%s\n' "$l"; done
fi
`, sshkit.ShellQuote(currentDir), sshkit.ShellQuote(remoteCand))
				if shaOut, sErr := runDirScript(client, depDir, shaScript); sErr == nil {
					for _, line := range strings.Split(shaOut, "\n") {
						rest, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "__DASHBORD_CURSHA__=")
						if !ok {
							continue
						}
						liveHash, filePart := parseSHALine(rest)
						if liveHash == "" || filePart == "" {
							continue
						}
						cleanRel := strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(filePart, "./")), "/")
						if prevFP, exists := prevManifest[cleanRel]; exists {
							prevHash := manifestSHA256(prevFP)
							if prevHash != "" && !strings.EqualFold(liveHash, prevHash) {
								preserveSet[cleanRel] = true
							}
						}
					}
				}
			}
		}
	}

	if len(preserveSet) == 0 {
		return nil
	}

	preserveList := make([]string, 0, len(preserveSet))
	for p := range preserveSet {
		preserveList = append(preserveList, p)
	}
	sort.Strings(preserveList)

	listLocal, err := writeTempNULList(preserveList)
	if err != nil {
		return err
	}
	defer os.Remove(listLocal)

	remoteList := path.Join(stageDir, "preserve.list")
	if err := client.UploadFile(ctx, listLocal, remoteList, nil); err != nil {
		return fmt.Errorf("上传运行期保留文件清单失败: %w", err)
	}

	qCur, qRel, qList := sshkit.ShellQuote(currentDir), sshkit.ShellQuote(targetReleaseDir), sshkit.ShellQuote(remoteList)
	applyScript := fmt.Sprintf(`set -e
cur_real=$(cd %s && pwd -P)
rel_real=$(cd %s && pwd -P)
if [ "$cur_real" = "$rel_real" ]; then exit 0; fi
if ! (cd "$cur_real" && xargs -0 -r cp -afl --parents -t "$rel_real" < %s) 2>/dev/null; then
  (cd "$rel_real" && xargs -0 -r rm -f < %s) 2>/dev/null || true
  (cd "$cur_real" && tar -cf - --null -T %s) | (cd "$rel_real" && tar -xpf -)
fi
`, qCur, qRel, qList, qList, qList)

	if out, err := runDirScript(client, depDir, applyScript); err != nil {
		return fmt.Errorf("保留运行期产生的文件失败: %w (%s)", err, strings.TrimSpace(out))
	}
	if emit != nil {
		emit("preserve", "已自动保留 %d 个运行期文件（不覆盖、不删除）：%s", len(preserveList), formatFileSample(preserveList, 6))
	}
	return nil
}

func writeTempNULList(items []string) (string, error) {
	f, err := os.CreateTemp("", "dashbord-nullist-*.list")
	if err != nil {
		return "", err
	}
	name := f.Name()
	var buf bytes.Buffer
	for _, it := range items {
		buf.WriteString(it)
		buf.WriteByte(0)
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

// parseSHALine parses `<hex_sha256>  <path>` or `<hex_sha256> *<path>` (including GNU coreutils leading `\` escaped lines).
func parseSHALine(line string) (hash, filePath string) {
	escaped := false
	if strings.HasPrefix(line, `\`) {
		escaped = true
		line = line[1:]
	}
	if len(line) < 66 {
		return "", ""
	}
	hash = line[:64]
	for i := 0; i < len(hash); i++ {
		c := hash[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return "", ""
		}
	}
	rest := line[64:]
	if len(rest) < 2 || rest[0] != ' ' || (rest[1] != ' ' && rest[1] != '*') {
		return "", ""
	}
	filePath = rest[2:]
	if escaped {
		filePath = strings.ReplaceAll(filePath, `\n`, "\n")
		filePath = strings.ReplaceAll(filePath, `\\`, `\`)
	}
	return strings.ToLower(hash), filePath
}

// syncSharedDirs mounts persistent directories configured in dep.SharedDirs under <depDir>/shared/<dir>
// and symlinks them into the target release directory (or current release on config_sync).
// Existing real directories in current/<dir> or initial seed files in releases/<ver>/<dir> are merged
// into shared/<dir> without overwriting or deleting any existing runtime files.
func (e *Engine) syncSharedDirs(
	client sshkit.Target,
	dep *store.Deployment,
	relVersion string,
	hasReleaseDir bool,
	emit func(stage, format string, args ...any),
) error {
	if dep == nil || dep.ProcessMode == "legacy" {
		return nil
	}
	sharedDirs := store.NormalizeSharedDirs(dep.SharedDirs)
	if len(sharedDirs) == 0 {
		return nil
	}

	depDir := dep.EffectiveRemoteDir()
	labels := make([]string, 0, len(sharedDirs))
	for _, sd := range sharedDirs {
		labels = append(labels, "shared/"+sd)
	}

	if client.IsLocal() && sshkit.IsLocalPathUserWritable(depDir) {
		if err := syncSharedDirsLocal(depDir, sharedDirs, relVersion, hasReleaseDir); err != nil {
			return err
		}
		if emit != nil {
			emit("config", "已挂载持久化数据目录（重发版不覆盖、不删除）: %s", strings.Join(labels, ", "))
		}
		return nil
	}

	var sb strings.Builder
	sb.WriteString(`set -e
copy_dir_noclobber() {
  src_d="$1"
  dst_d="$2"
  [ -d "$src_d" ] && [ ! -L "$src_d" ] || return 0
  (
    cd "$src_d"
    find . -type d -exec mkdir -p "$dst_d/{}" \;
    find . -type f | while IFS= read -r rel_f; do
      [ -e "$dst_d/$rel_f" ] || cp -p "$rel_f" "$dst_d/$rel_f"
    done
  )
}
cur_real=""
if [ -d ` + sshkit.ShellQuote(path.Join(depDir, "current")) + ` ]; then
  cur_real=$(cd ` + sshkit.ShellQuote(path.Join(depDir, "current")) + ` 2>/dev/null && pwd -P || true)
fi
`)

	for _, relDir := range sharedDirs {
		sharedPath := path.Join(depDir, "shared", relDir)
		qShared := sshkit.ShellQuote(sharedPath)
		qRelSub := sshkit.ShellQuote(relDir)

		sb.WriteString(fmt.Sprintf("mkdir -p %s\n", qShared))
		sb.WriteString(fmt.Sprintf(`if [ -n "$cur_real" ]; then
  copy_dir_noclobber "$cur_real/"%s %s
fi
`, qRelSub, qShared))

		if relVersion != "" {
			relRoot := path.Join(depDir, "releases", relVersion)
			relTarget := path.Join(relRoot, relDir)
			qRelRoot := sshkit.ShellQuote(relRoot)
			qRelTarget := sshkit.ShellQuote(relTarget)
			qRelParent := sshkit.ShellQuote(path.Dir(relTarget))
			if hasReleaseDir {
				sb.WriteString(fmt.Sprintf(`copy_dir_noclobber %s %s
if [ -L %s ]; then rm -f %s; elif [ -e %s ]; then rm -rf %s; fi
mkdir -p %s
ln -s %s %s
`, qRelTarget, qShared, qRelTarget, qRelTarget, qRelTarget, qRelTarget, qRelParent, qShared, qRelTarget))
			} else {
				// config_sync: migrate and symlink inside the active release directory if it exists
				sb.WriteString(fmt.Sprintf(`if [ -d %s ]; then
  copy_dir_noclobber %s %s
  if [ -L %s ]; then rm -f %s; elif [ -e %s ]; then rm -rf %s; fi
  mkdir -p %s
  ln -s %s %s
fi
`, qRelRoot, qRelTarget, qShared, qRelTarget, qRelTarget, qRelTarget, qRelTarget, qRelParent, qShared, qRelTarget))
			}
		}
	}

	if out, err := runDirScript(client, depDir, sb.String()); err != nil {
		return fmt.Errorf("挂载持久化共享目录失败: %w (%s)", err, strings.TrimSpace(out))
	}
	if emit != nil {
		emit("config", "已挂载持久化数据目录（重发版不覆盖、不删除）: %s", strings.Join(labels, ", "))
	}
	return nil
}

func syncSharedDirsLocal(depDir string, sharedDirs []string, relVersion string, hasReleaseDir bool) error {
	var resolvedCur string
	if c, err := filepath.EvalSymlinks(filepath.FromSlash(path.Join(depDir, "current"))); err == nil {
		if st, sErr := os.Stat(c); sErr == nil && st.IsDir() {
			resolvedCur = c
		}
	}

	for _, relDir := range sharedDirs {
		sharedPath := filepath.FromSlash(path.Join(depDir, "shared", relDir))
		if err := os.MkdirAll(sharedPath, 0o755); err != nil {
			return fmt.Errorf("创建共享目录 %s 失败: %w", sharedPath, err)
		}

		// 1. Migrate existing real directory from current/<relDir> without overwriting shared files
		if resolvedCur != "" {
			curTarget := filepath.Join(resolvedCur, filepath.FromSlash(relDir))
			if err := copyDirNoClobberLocal(curTarget, sharedPath); err != nil {
				return err
			}
		}

		// 2. Seed missing files from releases/<relVersion>/<relDir> and replace with symlink
		if relVersion != "" {
			relRoot := filepath.FromSlash(path.Join(depDir, "releases", relVersion))
			if !hasReleaseDir {
				if st, err := os.Stat(relRoot); err != nil || !st.IsDir() {
					continue
				}
			}
			relTarget := filepath.Join(relRoot, filepath.FromSlash(relDir))
			if lstat, err := os.Lstat(relTarget); err == nil {
				if lstat.Mode()&os.ModeSymlink == 0 && lstat.IsDir() {
					if err := copyDirNoClobberLocal(relTarget, sharedPath); err != nil {
						return err
					}
				}
				if err := os.RemoveAll(relTarget); err != nil {
					return fmt.Errorf("清理版本内目录 %s 失败: %w", relTarget, err)
				}
			}
			if err := os.MkdirAll(filepath.Dir(relTarget), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(sharedPath, relTarget); err != nil {
				return fmt.Errorf("软链共享目录 %s -> %s 失败: %w", relTarget, sharedPath, err)
			}
		}
	}
	return nil
}

func copyDirNoClobberLocal(srcDir, dstDir string) error {
	lstat, err := os.Lstat(srcDir)
	if err != nil || lstat.Mode()&os.ModeSymlink != 0 || !lstat.IsDir() {
		return nil
	}
	return filepath.WalkDir(srcDir, func(p string, d os.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil || rel == "." {
			return nil
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if _, existsErr := os.Lstat(target); existsErr == nil {
			return nil // Do not overwrite existing persistent file
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return copyFileLocal(p, target)
	})
}
