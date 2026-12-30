// 发布期间按实例共享规则保留运行数据，显式覆盖与首次初始化分别处理。
package deployer

import (
	"bytes"
	"context"
	"crypto/rand"
	"dashbord/modules/deploy/records"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/deploy/model"
	deploystore "dashbord/modules/deploy/store"
	"dashbord/modules/hostkit/sshkit"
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

func shouldSkipRuntimePreserve(relPath string, sharedRules []deploymodel.SharedPathRule, configFiles []deploymodel.ConfigFile) bool {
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
	for _, sr := range sharedRules {
		if clean == sr.Path || strings.HasPrefix(clean, sr.Path+"/") {
			return true
		}
	}
	return false
}

// SharedTargetState summarizes the live state of EffectiveSharedPaths on the target machine.
type SharedTargetState struct {
	Initialized map[string]bool   // true if shared/<path> (or legacy current/<path>) already exists on target
	IsDir       map[string]bool   // true if target entry is a directory
	FileSHA256  map[string]string // lowercase sha256 when target entry is a regular file <= 16 MiB
	FileSize    map[string]int64  // byte size when target entry is a regular file
	HasBackup   map[string]bool   // true if shared/<path>.bak exists on target
}

func newSharedTargetState() *SharedTargetState {
	return &SharedTargetState{
		Initialized: make(map[string]bool),
		IsDir:       make(map[string]bool),
		FileSHA256:  make(map[string]string),
		FileSize:    make(map[string]int64),
		HasBackup:   make(map[string]bool),
	}
}

const maxConfigHashBytes = 16 << 20 // 16 MiB cap for automatic config SHA-256 comparison

// ProbeTargetSharedState inspects <depDir>/shared/<path> (with fallback to <depDir>/current/<path>)
// in a single target round-trip so Deploy can skip packing already-initialized paths and the UI can
// display initialization / config diff status.
func ProbeTargetSharedState(client sshkit.Target, dep *deploymodel.Deployment, rules []deploymodel.SharedPathRule) *SharedTargetState {
	st := newSharedTargetState()
	if client == nil || dep == nil || len(rules) == 0 {
		return st
	}
	depDir := dep.EffectiveRemoteDir()
	norm := deploymodel.NormalizeSharedPaths(rules)
	if len(norm) == 0 {
		return st
	}

	if client.IsLocal() && sshkit.IsLocalPathUserWritable(depDir) {
		for _, r := range norm {
			sharedP := filepath.FromSlash(path.Join(depDir, "shared", r.Path))
			bakP := sharedP + ".bak"
			if _, err := os.Lstat(bakP); err == nil {
				st.HasBackup[r.Path] = true
			}
			info, err := os.Stat(sharedP)
			if err != nil {
				// Check legacy unmigrated path inside current/
				curP := filepath.FromSlash(path.Join(depDir, "current", r.Path))
				info, err = os.Stat(curP)
				sharedP = curP
			}
			if err != nil {
				continue
			}
			st.Initialized[r.Path] = true
			if info.IsDir() {
				st.IsDir[r.Path] = true
			} else if info.Mode().IsRegular() {
				st.FileSize[r.Path] = info.Size()
				if info.Size() <= maxConfigHashBytes {
					if h, hErr := fileSHA256(sharedP); hErr == nil {
						st.FileSHA256[r.Path] = strings.ToLower(h)
					}
				}
			}
		}
		return st
	}

	var sb strings.Builder
	sb.WriteString(`sha_file() {
  f="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$f" 2>/dev/null | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$f" 2>/dev/null | awk '{print $1}'
  fi
}
`)
	for _, r := range norm {
		sharedP := path.Join(depDir, "shared", r.Path)
		curP := path.Join(depDir, "current", r.Path)
		bakP := sharedP + ".bak"
		qKey := sshkit.ShellQuote(r.Path)
		qShared := sshkit.ShellQuote(sharedP)
		qCur := sshkit.ShellQuote(curP)
		qBak := sshkit.ShellQuote(bakP)
		sb.WriteString(fmt.Sprintf(`bak=0
[ -e %s ] && bak=1
target=""
if [ -e %s ]; then target=%s; elif [ -e %s ]; then target=%s; fi
if [ -z "$target" ]; then
  printf '__DASHBORD_SSTAT__=%%s\tnone\t0\t\t%%s\n' %s "$bak"
elif [ -d "$target" ]; then
  printf '__DASHBORD_SSTAT__=%%s\tdir\t0\t\t%%s\n' %s "$bak"
elif [ -f "$target" ]; then
  sz=$(wc -c < "$target" 2>/dev/null | tr -d ' ' || echo 0)
  sh=""
  if [ "${sz:-0}" -le %d ] 2>/dev/null; then sh=$(sha_file "$target"); fi
  printf '__DASHBORD_SSTAT__=%%s\tfile\t%%s\t%%s\t%%s\n' %s "${sz:-0}" "$sh" "$bak"
fi
`, qBak, qShared, qShared, qCur, qCur, qKey, qKey, maxConfigHashBytes, qKey))
	}

	out, err := runDirScript(client, depDir, sb.String())
	if err != nil {
		return st
	}
	for _, line := range strings.Split(out, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "__DASHBORD_SSTAT__=")
		if !ok {
			continue
		}
		parts := strings.Split(rest, "\t")
		if len(parts) < 5 {
			continue
		}
		relP, kind, szStr, shaStr, bakStr := parts[0], parts[1], parts[2], parts[3], parts[4]
		if bakStr == "1" {
			st.HasBackup[relP] = true
		}
		switch kind {
		case "dir":
			st.Initialized[relP] = true
			st.IsDir[relP] = true
		case "file":
			st.Initialized[relP] = true
			sz, _ := strconv.ParseInt(strings.TrimSpace(szStr), 10, 64)
			st.FileSize[relP] = sz
			if shaStr != "" {
				st.FileSHA256[relP] = strings.ToLower(strings.TrimSpace(shaStr))
			}
		}
	}
	return st
}

// ComputePrePackExtraIgnores returns relative paths in rules that are ALREADY initialized on target
// and should be skipped during local archive packing (saving compression CPU & upload bandwidth).
func ComputePrePackExtraIgnores(rules []deploymodel.SharedPathRule, state *SharedTargetState, opts DeployOptions) []string {
	if state == nil || len(rules) == 0 {
		return nil
	}
	overrideSet := toCleanPathSet(opts.OverrideConfigs)
	fillSet := toCleanPathSet(opts.FillMissingPaths)
	reinitSet := toCleanPathSet(opts.ReinitPaths)

	var extra []string
	for _, r := range deploymodel.NormalizeSharedPaths(rules) {
		if !state.Initialized[r.Path] {
			continue // First deploy: must pack & upload from local!
		}
		if reinitSet[r.Path] {
			continue
		}
		if r.Mode == deploymodel.SharedModeProtectedConfig {
			if overrideSet[r.Path] {
				continue // User explicitly opted in to overwrite this config file on this deploy
			}
			extra = append(extra, r.Path)
		} else {
			if fillSet[r.Path] {
				continue // User requested filling missing seed files from local
			}
			extra = append(extra, r.Path)
		}
	}
	return extra
}

func toCleanPathSet(items []string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, raw := range items {
		s := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
		for strings.HasPrefix(s, "./") {
			s = strings.TrimPrefix(s, "./")
		}
		s = strings.Trim(s, "/")
		if s == "" {
			continue
		}
		c := path.Clean(s)
		if c != "" && c != "." && c != ".." && !strings.HasPrefix(c, "../") {
			m[c] = true
		}
	}
	return m
}

// preserveRuntimeFiles inspects <depDir>/current before switching `current` to targetReleaseDir and
// carries forward files generated or modified at runtime (e.g. uploads/, SQLite databases, runtime state)
// so re-deployments, rollbacks, and old-release pruning never delete or overwrite runtime user data.
func (e *Engine) preserveRuntimeFiles(
	ctx context.Context,
	client sshkit.Target,
	proj *records.Project,
	dep *deploymodel.Deployment,
	prevManifest map[string]string,
	nextManifest map[string]string,
	targetReleaseDir string,
	emit func(stage, format string, args ...any),
) error {
	if dep == nil || dep.ProcessMode == "legacy" {
		return nil
	}
	rules := deploystore.EffectiveSharedPaths(proj, dep)
	depDir := dep.EffectiveRemoteDir()
	if client.IsLocal() && sshkit.IsLocalPathUserWritable(depDir) {
		return preserveRuntimeFilesLocal(dep, rules, prevManifest, nextManifest, targetReleaseDir, emit)
	}
	return preserveRuntimeFilesRemote(ctx, client, dep, rules, prevManifest, nextManifest, targetReleaseDir, emit)
}

func preserveRuntimeFilesLocal(
	dep *deploymodel.Deployment,
	sharedRules []deploymodel.SharedPathRule,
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
			for _, sr := range sharedRules {
				if relSlash == sr.Path || strings.HasPrefix(relSlash, sr.Path+"/") {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if shouldSkipRuntimePreserve(relSlash, sharedRules, dep.ConfigFiles) {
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
	dep *deploymodel.Deployment,
	sharedRules []deploymodel.SharedPathRule,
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

	preserveSet := make(map[string]bool)
	hashCandidates := make([]string, 0)

	for _, line := range strings.Split(scanOut, "\n") {
		rawRel, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "__DASHBORD_CURFILE__=")
		if !ok {
			continue
		}
		rawRel = strings.TrimPrefix(rawRel, "./")
		cleanRel := strings.TrimPrefix(path.Clean("/"+rawRel), "/")
		if shouldSkipRuntimePreserve(cleanRel, sharedRules, dep.ConfigFiles) {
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

// SharedSyncOptions 只包含本次确认的共享路径。补缺决定打包时是否保留种子文件，不授予覆盖已有文件的权限。
type SharedSyncOptions struct {
	OverrideConfigs  []string
	FillMissingPaths []string
	ReinitPaths      []string
}

// syncSharedDirs preserves compatibility with callers testing dep.SharedDirs directly.
func (e *Engine) syncSharedDirs(
	client sshkit.Target,
	dep *deploymodel.Deployment,
	relVersion string,
	hasReleaseDir bool,
	emit func(stage, format string, args ...any),
) error {
	return e.syncSharedPaths(client, nil, dep, relVersion, hasReleaseDir, SharedSyncOptions{}, emit)
}

// syncSharedPaths manages both `seed_once` (initial data files/directories) and `protected_config`
// (config files uploaded on first deploy, preserved thereafter unless explicitly overridden with `.bak` backup)
// inside <depDir>/shared/<path> and symlinks them into the active release directory.
func (e *Engine) syncSharedPaths(
	client sshkit.Target,
	proj *records.Project,
	dep *deploymodel.Deployment,
	relVersion string,
	hasReleaseDir bool,
	opts SharedSyncOptions,
	emit func(stage, format string, args ...any),
) error {
	if dep == nil || dep.ProcessMode == "legacy" {
		return nil
	}
	rules := deploystore.EffectiveSharedPaths(proj, dep)
	if len(rules) == 0 {
		return nil
	}

	overrideSet := toCleanPathSet(opts.OverrideConfigs)
	reinitSet := toCleanPathSet(opts.ReinitPaths)
	depDir := dep.EffectiveRemoteDir()

	if client.IsLocal() && sshkit.IsLocalPathUserWritable(depDir) {
		logs, err := syncSharedPathsLocal(depDir, rules, relVersion, hasReleaseDir, overrideSet, reinitSet)
		if err != nil {
			return err
		}
		if emit != nil {
			for _, msg := range logs {
				emit("config", "%s", msg)
			}
		}
		return nil
	}

	return syncSharedPathsRemote(client, depDir, rules, relVersion, hasReleaseDir, overrideSet, reinitSet, emit)
}

func syncSharedPathsLocal(
	depDir string,
	rules []deploymodel.SharedPathRule,
	relVersion string,
	hasReleaseDir bool,
	overrideSet map[string]bool,
	reinitSet map[string]bool,
) ([]string, error) {
	var resolvedCur string
	if c, err := filepath.EvalSymlinks(filepath.FromSlash(path.Join(depDir, "current"))); err == nil {
		if st, sErr := os.Stat(c); sErr == nil && st.IsDir() {
			resolvedCur = c
		}
	}

	stamp := time.Now().Format("20060102-150405")
	var logs []string
	var mountedLabels []string

	for _, rule := range rules {
		relPath := rule.Path
		sharedPath := filepath.FromSlash(path.Join(depDir, "shared", relPath))
		forceOverwrite := reinitSet[relPath] || (rule.Mode == deploymodel.SharedModeProtectedConfig && overrideSet[relPath])

		var curTarget string
		if resolvedCur != "" {
			curTarget = filepath.Join(resolvedCur, filepath.FromSlash(relPath))
		}

		var relRoot, relTarget string
		canLinkRelease := false
		if relVersion != "" {
			relRoot = filepath.FromSlash(path.Join(depDir, "releases", relVersion))
			if hasReleaseDir {
				canLinkRelease = true
			} else if st, err := os.Stat(relRoot); err == nil && st.IsDir() {
				canLinkRelease = true
			}
			if canLinkRelease {
				relTarget = filepath.Join(relRoot, filepath.FromSlash(relPath))
			}
		}

		// Determine whether this rule manages a regular file or a directory
		kind := detectLocalSharedKind(sharedPath, curTarget, relTarget, rule)
		if kind == "skip" {
			continue
		}

		if kind == "file" {
			if err := os.MkdirAll(filepath.Dir(sharedPath), 0o755); err != nil {
				return nil, err
			}
			sharedExists := false
			if st, err := os.Lstat(sharedPath); err == nil && st.Mode().IsRegular() {
				sharedExists = true
			}
			// 1. Seamless migration from unmigrated real file in current/<relPath>
			if !sharedExists && curTarget != "" {
				if cst, err := os.Lstat(curTarget); err == nil && cst.Mode().IsRegular() {
					if err := copyFileLocal(curTarget, sharedPath); err != nil {
						return nil, err
					}
					sharedExists = true
				}
			}
			// 2. Seed on first deploy OR overwrite when explicitly requested (with .bak backup)
			if relTarget != "" {
				if rst, err := os.Lstat(relTarget); err == nil && rst.Mode().IsRegular() {
					if !sharedExists {
						if err := copyFileLocal(relTarget, sharedPath); err != nil {
							return nil, err
						}
						sharedExists = true
						logs = append(logs, fmt.Sprintf("首次初始化文件已落盘至 shared/%s", relPath))
					} else if forceOverwrite {
						_ = copyFileLocal(sharedPath, sharedPath+".bak")
						_ = copyFileLocal(sharedPath, sharedPath+".bak-"+stamp)
						if err := copyFileLocal(relTarget, sharedPath); err != nil {
							return nil, err
						}
						logs = append(logs, fmt.Sprintf("已备份 shared/%s.bak 并更新远端文件 shared/%s", relPath, relPath))
					}
				}
			}
			if sharedExists && canLinkRelease && relTarget != "" {
				_ = os.RemoveAll(relTarget)
				if err := os.MkdirAll(filepath.Dir(relTarget), 0o755); err != nil {
					return nil, err
				}
				if err := os.Symlink(sharedPath, relTarget); err != nil {
					return nil, fmt.Errorf("软链共享文件 %s -> %s 失败: %w", relTarget, sharedPath, err)
				}
				mountedLabels = append(mountedLabels, "shared/"+relPath)
			}
			continue
		}

		// Directory handling
		sharedDirExists := false
		if st, err := os.Stat(sharedPath); err == nil && st.IsDir() {
			sharedDirExists = true
		}

		if sharedDirExists && forceOverwrite && relTarget != "" {
			if rst, err := os.Lstat(relTarget); err == nil && rst.Mode()&os.ModeSymlink == 0 && rst.IsDir() {
				bakDir := sharedPath + ".bak"
				_ = os.RemoveAll(bakDir)
				_ = os.Rename(sharedPath, bakDir)
				sharedDirExists = false
				logs = append(logs, fmt.Sprintf("已备份原目录至 shared/%s.bak 并重新初始化 shared/%s", relPath, relPath))
			}
		}

		if err := os.MkdirAll(sharedPath, 0o755); err != nil {
			return nil, fmt.Errorf("创建共享目录 %s 失败: %w", sharedPath, err)
		}

		if curTarget != "" {
			if err := copyDirNoClobberLocal(curTarget, sharedPath); err != nil {
				return nil, err
			}
		}

		if canLinkRelease && relTarget != "" {
			if lstat, err := os.Lstat(relTarget); err == nil {
				if lstat.Mode()&os.ModeSymlink == 0 && lstat.IsDir() {
					if err := copyDirNoClobberLocal(relTarget, sharedPath); err != nil {
						return nil, err
					}
				}
				if err := os.RemoveAll(relTarget); err != nil {
					return nil, fmt.Errorf("清理版本内目录 %s 失败: %w", relTarget, err)
				}
			}
			if err := os.MkdirAll(filepath.Dir(relTarget), 0o755); err != nil {
				return nil, err
			}
			if err := os.Symlink(sharedPath, relTarget); err != nil {
				return nil, fmt.Errorf("软链共享目录 %s -> %s 失败: %w", relTarget, sharedPath, err)
			}
		}
		mountedLabels = append(mountedLabels, "shared/"+relPath)
	}

	if len(mountedLabels) > 0 {
		logs = append(logs, "已挂载持久化共享路径（重发版默认保护不覆盖）: "+strings.Join(mountedLabels, ", "))
	}
	return logs, nil
}

func detectLocalSharedKind(sharedPath, curTarget, relTarget string, rule deploymodel.SharedPathRule) string {
	for _, cand := range []string{relTarget, sharedPath, curTarget} {
		if cand == "" {
			continue
		}
		if st, err := os.Lstat(cand); err == nil && st.Mode()&os.ModeSymlink == 0 {
			if st.IsDir() {
				return "dir"
			}
			if st.Mode().IsRegular() {
				return "file"
			}
		}
	}
	if st, err := os.Stat(sharedPath); err == nil {
		if st.IsDir() {
			return "dir"
		}
		if st.Mode().IsRegular() {
			return "file"
		}
	}
	// Neither local archive nor remote shared/ has this entry yet:
	// create an empty directory only for directory-like seed_once rules (e.g. "uploads", "public/uploads").
	if rule.Mode == deploymodel.SharedModeProtectedConfig || deploymodel.GuessSharedPathMode(rule.Path) == deploymodel.SharedModeProtectedConfig || path.Ext(rule.Path) != "" {
		return "skip"
	}
	return "dir"
}

func syncSharedPathsRemote(
	client sshkit.Target,
	depDir string,
	rules []deploymodel.SharedPathRule,
	relVersion string,
	hasReleaseDir bool,
	overrideSet map[string]bool,
	reinitSet map[string]bool,
	emit func(stage, format string, args ...any),
) error {
	stamp := time.Now().Format("20060102-150405")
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

	mountedLabels := make([]string, 0, len(rules))
	for _, rule := range rules {
		relPath := rule.Path
		sharedPath := path.Join(depDir, "shared", relPath)
		forceOverwrite := reinitSet[relPath] || (rule.Mode == deploymodel.SharedModeProtectedConfig && overrideSet[relPath])
		defaultEmptyDir := !(rule.Mode == deploymodel.SharedModeProtectedConfig || deploymodel.GuessSharedPathMode(relPath) == deploymodel.SharedModeProtectedConfig || path.Ext(relPath) != "")

		qShared := sshkit.ShellQuote(sharedPath)
		qSharedParent := sshkit.ShellQuote(path.Dir(sharedPath))
		qRelSub := sshkit.ShellQuote(relPath)
		qBak := sshkit.ShellQuote(sharedPath + ".bak")
		qBakTs := sshkit.ShellQuote(sharedPath + ".bak-" + stamp)

		var relRoot, relTarget string
		if relVersion != "" {
			relRoot = path.Join(depDir, "releases", relVersion)
			relTarget = path.Join(relRoot, relPath)
		}
		qRelRoot := sshkit.ShellQuote(relRoot)
		qRelTarget := sshkit.ShellQuote(relTarget)
		qRelParent := sshkit.ShellQuote(path.Dir(relTarget))

		forceFlag := "0"
		if forceOverwrite {
			forceFlag = "1"
		}
		emptyDirFlag := "0"
		if defaultEmptyDir {
			emptyDirFlag = "1"
		}
		hasRelFlag := "0"
		if hasReleaseDir {
			hasRelFlag = "1"
		}

		sb.WriteString(fmt.Sprintf(`
# --- Rule: %s ---
shared_p=%s
rel_root=%s
rel_t=%s
force_ov=%s
empty_dir=%s
has_rel=%s
cur_t=""
[ -n "$cur_real" ] && cur_t="$cur_real/"%s

kind=""
if [ -n "$rel_t" ] && [ ! -L "$rel_t" ] && [ -f "$rel_t" ]; then kind="file"
elif [ -n "$rel_t" ] && [ ! -L "$rel_t" ] && [ -d "$rel_t" ]; then kind="dir"
elif [ -f "$shared_p" ]; then kind="file"
elif [ -d "$shared_p" ]; then kind="dir"
elif [ -n "$cur_t" ] && [ ! -L "$cur_t" ] && [ -f "$cur_t" ]; then kind="file"
elif [ -n "$cur_t" ] && [ ! -L "$cur_t" ] && [ -d "$cur_t" ]; then kind="dir"
elif [ "$empty_dir" = "1" ]; then kind="dir"
fi

can_link=0
if [ -n "$rel_root" ]; then
  if [ "$has_rel" = "1" ] || [ -d "$rel_root" ]; then can_link=1; fi
fi

if [ "$kind" = "file" ]; then
  mkdir -p %s
  if [ ! -f "$shared_p" ] && [ -n "$cur_t" ] && [ ! -L "$cur_t" ] && [ -f "$cur_t" ]; then
    cp -p "$cur_t" "$shared_p"
  fi
  if [ -n "$rel_t" ] && [ ! -L "$rel_t" ] && [ -f "$rel_t" ]; then
    if [ ! -f "$shared_p" ]; then
      cp -p "$rel_t" "$shared_p"
      printf '__DASHBORD_SLOG__=首次初始化文件已落盘至 shared/%%s\n' %s
    elif [ "$force_ov" = "1" ]; then
      cp -p "$shared_p" %s 2>/dev/null || true
      cp -p "$shared_p" %s 2>/dev/null || true
      cp -p "$rel_t" "$shared_p"
      printf '__DASHBORD_SLOG__=已备份 shared/%%s.bak 并覆盖更新远端文件 shared/%%s\n' %s %s
    fi
  fi
  if [ -f "$shared_p" ] && [ "$can_link" = "1" ]; then
    if [ -L "$rel_t" ]; then rm -f "$rel_t"; elif [ -e "$rel_t" ]; then rm -rf "$rel_t"; fi
    mkdir -p %s
    ln -s "$shared_p" "$rel_t"
  fi
elif [ "$kind" = "dir" ]; then
  if [ -d "$shared_p" ] && [ "$force_ov" = "1" ] && [ -n "$rel_t" ] && [ ! -L "$rel_t" ] && [ -d "$rel_t" ]; then
    rm -rf %s
    mv "$shared_p" %s
    printf '__DASHBORD_SLOG__=已备份原目录至 shared/%%s.bak 并重新初始化 shared/%%s\n' %s %s
  fi
  mkdir -p "$shared_p"
  if [ -n "$cur_t" ]; then copy_dir_noclobber "$cur_t" "$shared_p"; fi
  if [ "$can_link" = "1" ]; then
    copy_dir_noclobber "$rel_t" "$shared_p"
    if [ -L "$rel_t" ]; then rm -f "$rel_t"; elif [ -e "$rel_t" ]; then rm -rf "$rel_t"; fi
    mkdir -p %s
    ln -s "$shared_p" "$rel_t"
  fi
fi
`, relPath, qShared, qRelRoot, qRelTarget, forceFlag, emptyDirFlag, hasRelFlag, qRelSub,
			qSharedParent, qRelSub, qBak, qBakTs, qRelSub, qRelSub, qRelParent,
			qBak, qBak, qRelSub, qRelSub, qRelParent))
		mountedLabels = append(mountedLabels, "shared/"+relPath)
	}

	out, err := runDirScript(client, depDir, sb.String())
	if err != nil {
		return fmt.Errorf("同步持久化与配置路径失败: %w (%s)", err, strings.TrimSpace(out))
	}
	if emit != nil {
		for _, line := range strings.Split(out, "\n") {
			if msg, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "__DASHBORD_SLOG__="); ok && strings.TrimSpace(msg) != "" {
				emit("config", "%s", msg)
			}
		}
		if len(mountedLabels) > 0 {
			emit("config", "已挂载持久化共享路径（重发版默认保护不覆盖）: %s", strings.Join(mountedLabels, ", "))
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
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return copyFileLocal(p, target)
	})
}
