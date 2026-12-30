// 部署模块负责实例共享路径的状态查询、差异核对与文件操作。
package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"dashbord/modules/deploy/deployer"
	deploystore "dashbord/modules/deploy/store"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

const maxSharedInspectBytes = 2 << 20 // 2 MiB max inline diff/editor payload

type SharedPathStatusItem struct {
	Path           string `json:"path"`
	Mode           string `json:"mode"` // seed_once | protected_config
	FromProject    bool   `json:"from_project"`
	FromDeployment bool   `json:"from_deployment"`
	Initialized    bool   `json:"initialized"`
	IsDir          bool   `json:"is_dir"`
	HasBackup      bool   `json:"has_backup"`
	LocalExists    bool   `json:"local_exists"`
	LocalIsDir     bool   `json:"local_is_dir"`
	LocalSize      int64  `json:"local_size"`
	LocalSHA256    string `json:"local_sha256,omitempty"`
	RemoteSize     int64  `json:"remote_size"`
	RemoteSHA256   string `json:"remote_sha256,omitempty"`
	Status         string `json:"status"` // uninitialized | synced | modified | remote_only | initialized_dir
}

func cleanSharedRelPath(raw string) (string, error) {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	for strings.HasPrefix(s, "./") {
		s = strings.TrimPrefix(s, "./")
	}
	s = strings.Trim(s, "/")
	if s == "" || strings.ContainsRune(s, 0) {
		return "", errors.New("共享路径不能为空")
	}
	c := path.Clean(s)
	if c == "" || c == "." || c == ".." || strings.HasPrefix(c, "../") {
		return "", errors.New("非法的相对路径")
	}
	if c == ".env" || c == ".manifest.json" {
		return "", fmt.Errorf("路径 %s 由系统内置机制托管", c)
	}
	return c, nil
}

// resolveLocalProjectPath locates where a deployment-relative path lives inside the local project directory
// or explicit ArtifactMappings so pre-deploy diffing and manual seed/push actions match packMappingsToTarGz.
func resolveLocalProjectPath(proj *records.Project, relPath string) (absPath string, exists bool, isDir bool) {
	if proj == nil {
		return "", false, false
	}
	cleanRel, err := cleanSharedRelPath(relPath)
	if err != nil {
		return "", false, false
	}
	workDir := model.ExpandLocalPath(strings.TrimSpace(proj.LocalDir))

	// Check explicit ArtifactMappings in reverse order (later mappings override earlier ones).
	for i := len(proj.ArtifactMappings) - 1; i >= 0; i-- {
		m := proj.ArtifactMappings[i]
		src := model.ExpandLocalPath(strings.TrimSpace(m.Source))
		if src == "" {
			continue
		}
		if !filepath.IsAbs(src) && workDir != "" {
			src = filepath.Join(workDir, src)
		}
		tgt := strings.Trim(filepath.ToSlash(strings.TrimSpace(m.Target)), "/")
		if tgt == "." {
			tgt = ""
		}
		st, sErr := os.Stat(src)
		if sErr != nil {
			continue
		}
		if !st.IsDir() {
			dest := tgt
			if dest == "" {
				dest = filepath.Base(src)
			}
			if dest == cleanRel {
				return src, true, false
			}
			continue
		}
		var cand string
		if tgt == "" {
			cand = filepath.Join(src, filepath.FromSlash(cleanRel))
		} else if cleanRel == tgt {
			cand = src
		} else if strings.HasPrefix(cleanRel, tgt+"/") {
			sub := strings.TrimPrefix(cleanRel, tgt+"/")
			cand = filepath.Join(src, filepath.FromSlash(sub))
		}
		if cand != "" {
			if cst, cErr := os.Stat(cand); cErr == nil {
				return cand, true, cst.IsDir()
			}
		}
	}

	if workDir == "" {
		return "", false, false
	}
	if wst, err := os.Stat(workDir); err == nil {
		if !wst.IsDir() {
			if filepath.Base(workDir) == cleanRel {
				return workDir, true, false
			}
			return "", false, false
		}
		cand := filepath.Join(workDir, filepath.FromSlash(cleanRel))
		if cst, cErr := os.Stat(cand); cErr == nil {
			return cand, true, cst.IsDir()
		}
		return cand, false, false
	}
	return "", false, false
}

func localFileSHA256AndSize(absPath string, maxBytes int64) (string, int64, error) {
	st, err := os.Stat(absPath)
	if err != nil {
		return "", 0, err
	}
	if !st.Mode().IsRegular() {
		return "", 0, nil
	}
	sz := st.Size()
	if maxBytes > 0 && sz > maxBytes {
		return "", sz, nil
	}
	f, err := os.Open(absPath)
	if err != nil {
		return "", sz, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", sz, err
	}
	return hex.EncodeToString(h.Sum(nil)), sz, nil
}

func (s *Server) acquireDeploymentTarget(ctx context.Context, host *deploymodel.Host) (sshkit.Target, func(), error) {
	if host == nil {
		return nil, nil, errors.New("未找到目标机器")
	}
	if !model.IsLocalHostID(host.ID) {
		if client, _, _, release, err := s.ensureSFTPPool().Acquire(ctx, host.Connection()); err == nil {
			return client, release, nil
		}
	}
	target, err := sshkit.ConnectTarget(ctx, host.Connection(), 12*time.Second)
	if err != nil {
		return nil, nil, err
	}
	return target, func() { _ = target.Close() }, nil
}

func runDepTargetScript(target sshkit.Target, depDir, script string) (string, error) {
	if target.IsLocal() && sshkit.IsLocalPathUserWritable(depDir) {
		return target.Run(script)
	}
	return target.RunSudo(script)
}

func discoverSharedPathSuggestions(proj *records.Project, existing []deploymodel.SharedPathRule) []deploymodel.SharedPathRule {
	if proj == nil {
		return nil
	}
	workDir := model.ExpandLocalPath(strings.TrimSpace(proj.LocalDir))
	if workDir == "" {
		return nil
	}
	st, err := os.Stat(workDir)
	if err != nil || !st.IsDir() {
		return nil
	}

	configured := make(map[string]bool, len(existing))
	for _, r := range existing {
		configured[r.Path] = true
	}

	var out []deploymodel.SharedPathRule
	addSuggestion := func(relPath, mode string) {
		relPath = strings.Trim(filepath.ToSlash(relPath), "/")
		if relPath == "" || configured[relPath] {
			return
		}
		configured[relPath] = true
		out = append(out, deploymodel.SharedPathRule{Path: relPath, Mode: mode})
	}

	seedCandidates := []string{"uploads", "public/uploads", "data", "storage", "media", "runtime", "var"}
	for _, cand := range seedCandidates {
		if info, err := os.Stat(filepath.Join(workDir, filepath.FromSlash(cand))); err == nil && info.IsDir() {
			addSuggestion(cand, deploymodel.SharedModeSeedOnce)
		}
	}

	skipConfigNames := map[string]bool{
		"package.json": true, "package-lock.json": true, "tsconfig.json": true,
		"tsconfig.app.json": true, "tsconfig.node.json": true, "jsconfig.json": true,
		"composer.json": true, "manifest.json": true, "docker-compose.yml": true,
		"docker-compose.yaml": true, "compose.yml": true, "compose.yaml": true,
		".goreleaser.yml": true, ".goreleaser.yaml": true, "pnpm-workspace.yaml": true,
	}
	isLikelyConfigName := func(name string) bool {
		low := strings.ToLower(name)
		if skipConfigNames[low] || strings.HasPrefix(low, ".") || strings.Contains(low, "example") || strings.Contains(low, "sample") || strings.Contains(low, "template") {
			return false
		}
		if strings.HasSuffix(low, ".db") || strings.HasSuffix(low, ".sqlite") || strings.HasSuffix(low, ".sqlite3") {
			return true
		}
		ext := path.Ext(low)
		switch ext {
		case ".yaml", ".yml", ".toml", ".ini", ".conf", ".properties":
			return true
		case ".json":
			return strings.Contains(low, "config") || strings.Contains(low, "setting") || strings.Contains(low, "prod")
		}
		return false
	}

	scanDirs := []string{"", "conf", "config", "configs", "etc", "data"}
	for _, sub := range scanDirs {
		dirAbs := workDir
		if sub != "" {
			dirAbs = filepath.Join(workDir, sub)
		}
		entries, err := os.ReadDir(dirAbs)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if !isLikelyConfigName(name) {
				continue
			}
			rel := name
			if sub != "" {
				rel = sub + "/" + name
			}
			low := strings.ToLower(name)
			if strings.HasSuffix(low, ".db") || strings.HasSuffix(low, ".sqlite") || strings.HasSuffix(low, ".sqlite3") {
				addSuggestion(rel, deploymodel.SharedModeSeedOnce)
			} else {
				addSuggestion(rel, deploymodel.SharedModeProtectedConfig)
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Mode != out[j].Mode {
			return out[i].Mode == deploymodel.SharedModeProtectedConfig
		}
		return out[i].Path < out[j].Path
	})
	if len(out) > 12 {
		out = out[:12]
	}
	return out
}

// GET /api/deployments/{id}/shared-status
func (s *Server) handleDeploymentSharedStatus(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if !s.checkLocalHostAllowed(w, dep.HostID) {
		return
	}
	proj, _ := s.Store.GetProject(dep.ProjectID)
	host, err := s.Store.GetHost(dep.HostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}

	var projRules []deploymodel.SharedPathRule
	if proj != nil {
		projRules = deploymodel.NormalizeSharedPaths(proj.SharedPaths)
	}
	depRules := deploymodel.NormalizeSharedPaths(append(append([]deploymodel.SharedPathRule(nil), dep.SharedPaths...), dirsAsRules(dep.SharedDirs)...))
	effective := deploystore.EffectiveSharedPaths(proj, dep)

	projSet := make(map[string]bool, len(projRules))
	for _, r := range projRules {
		projSet[r.Path] = true
	}
	depSet := make(map[string]bool, len(depRules))
	for _, r := range depRules {
		depSet[r.Path] = true
	}

	var targetState *deployer.SharedTargetState
	var probeErrStr string
	if len(effective) > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		target, release, tErr := s.acquireDeploymentTarget(ctx, host)
		if tErr != nil {
			probeErrStr = tErr.Error()
		} else {
			targetState = deployer.ProbeTargetSharedState(target, dep, effective)
			release()
		}
		cancel()
	}

	items := make([]SharedPathStatusItem, 0, len(effective))
	for _, rule := range effective {
		localAbs, localExists, localIsDir := resolveLocalProjectPath(proj, rule.Path)
		var localSHA string
		var localSize int64
		if localExists && !localIsDir {
			localSHA, localSize, _ = localFileSHA256AndSize(localAbs, 16<<20)
		}

		item := SharedPathStatusItem{
			Path:           rule.Path,
			Mode:           rule.Mode,
			FromProject:    projSet[rule.Path],
			FromDeployment: depSet[rule.Path],
			LocalExists:    localExists,
			LocalIsDir:     localIsDir,
			LocalSize:      localSize,
			LocalSHA256:    strings.ToLower(localSHA),
			Status:         "uninitialized",
		}
		if targetState != nil {
			item.Initialized = targetState.Initialized[rule.Path]
			item.IsDir = targetState.IsDir[rule.Path]
			item.HasBackup = targetState.HasBackup[rule.Path]
			item.RemoteSize = targetState.FileSize[rule.Path]
			item.RemoteSHA256 = targetState.FileSHA256[rule.Path]
		}

		if !item.Initialized {
			item.Status = "uninitialized"
		} else if item.IsDir || item.LocalIsDir {
			item.Status = "initialized_dir"
		} else if !item.LocalExists {
			item.Status = "remote_only"
		} else if item.LocalSHA256 != "" && item.RemoteSHA256 != "" {
			if strings.EqualFold(item.LocalSHA256, item.RemoteSHA256) {
				item.Status = "synced"
			} else {
				item.Status = "modified"
			}
		} else if item.LocalSize != item.RemoteSize {
			item.Status = "modified"
		} else {
			item.Status = "synced"
		}

		items = append(items, item)
	}

	suggestions := discoverSharedPathSuggestions(proj, effective)

	writeJSON(w, http.StatusOK, map[string]any{
		"items":       items,
		"suggestions": suggestions,
		"probe_error": probeErrStr,
		"shared_root": path.Join(dep.EffectiveRemoteDir(), "shared"),
	})
}

func dirsAsRules(dirs []string) []deploymodel.SharedPathRule {
	norm := deploymodel.NormalizeSharedDirs(dirs)
	out := make([]deploymodel.SharedPathRule, 0, len(norm))
	for _, d := range norm {
		out = append(out, deploymodel.SharedPathRule{Path: d, Mode: deploymodel.SharedModeSeedOnce})
	}
	return out
}

func readRemoteSharedBytes(target sshkit.Target, depDir, filePath string, maxBytes int64) ([]byte, bool, error) {
	if target.IsLocal() && sshkit.IsLocalPathUserWritable(depDir) {
		p := filepath.FromSlash(filePath)
		st, err := os.Stat(p)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, false, nil
			}
			return nil, false, err
		}
		if st.IsDir() {
			return nil, true, fmt.Errorf("路径 %s 是目录，不支持文本对比/编辑", filePath)
		}
		if st.Size() > maxBytes {
			return nil, true, fmt.Errorf("远端文件大小 (%d KB) 超过在线查看上限 (%d KB)", st.Size()/1024, maxBytes/1024)
		}
		b, err := os.ReadFile(p)
		return b, true, err
	}

	checkCmd := fmt.Sprintf(`if [ -d %s ]; then echo dir; elif [ -f %s ]; then wc -c < %s | tr -d ' '; else echo none; fi`,
		sshkit.ShellQuote(filePath), sshkit.ShellQuote(filePath), sshkit.ShellQuote(filePath))
	chk, err := runDepTargetScript(target, depDir, checkCmd)
	if err != nil {
		return nil, false, err
	}
	chk = strings.TrimSpace(chk)
	if chk == "none" || chk == "" {
		return nil, false, nil
	}
	if chk == "dir" {
		return nil, true, fmt.Errorf("路径 %s 是目录，不支持文本对比/编辑", filePath)
	}
	var sz int64
	_, _ = fmt.Sscanf(chk, "%d", &sz)
	if sz > maxBytes {
		return nil, true, fmt.Errorf("远端文件大小 (%d KB) 超过在线查看上限 (%d KB)", sz/1024, maxBytes/1024)
	}

	if raw, rErr := target.ReadRemoteFile(filePath); rErr == nil {
		return []byte(raw), true, nil
	}
	// Fallback via sudo/script for root-owned deployment directories
	out, err := runDepTargetScript(target, depDir, "cat "+sshkit.ShellQuote(filePath))
	if err != nil {
		return nil, true, err
	}
	return []byte(out), true, nil
}

// GET /api/deployments/{id}/shared-diff?path=config.yaml
func (s *Server) handleDeploymentSharedDiff(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if !s.checkLocalHostAllowed(w, dep.HostID) {
		return
	}
	relPath, err := cleanSharedRelPath(r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	proj, _ := s.Store.GetProject(dep.ProjectID)
	host, err := s.Store.GetHost(dep.HostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}

	mode := deploymodel.GuessSharedPathMode(relPath)
	for _, sr := range deploystore.EffectiveSharedPaths(proj, dep) {
		if sr.Path == relPath {
			mode = sr.Mode
			break
		}
	}

	localAbs, localExists, localIsDir := resolveLocalProjectPath(proj, relPath)
	if localExists && localIsDir {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("本地路径 %s 是目录，不支持文本对比", relPath))
		return
	}
	var localBytes []byte
	var localSHA string
	if localExists {
		st, err := os.Stat(localAbs)
		if err == nil && st.Size() > maxSharedInspectBytes {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("本地文件大小超过 %d MB 上限", maxSharedInspectBytes>>20))
			return
		}
		if b, rErr := os.ReadFile(localAbs); rErr == nil {
			localBytes = b
			sum := sha256.Sum256(b)
			localSHA = hex.EncodeToString(sum[:])
		}
	}

	target, release, err := s.acquireDeploymentTarget(r.Context(), host)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	depDir := dep.EffectiveRemoteDir()
	sharedFile := path.Join(depDir, "shared", relPath)
	remoteBytes, remoteExists, err := readRemoteSharedBytes(target, depDir, sharedFile, maxSharedInspectBytes)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !remoteExists {
		// Check fallback unmigrated file in current/<relPath>
		curFile := path.Join(depDir, "current", relPath)
		remoteBytes, remoteExists, err = readRemoteSharedBytes(target, depDir, curFile, maxSharedInspectBytes)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}

	hasBackup := false
	bakCheck, _ := runDepTargetScript(target, depDir, fmt.Sprintf("[ -f %s ] && echo 1 || echo 0", sshkit.ShellQuote(sharedFile+".bak")))
	if strings.TrimSpace(bakCheck) == "1" {
		hasBackup = true
	}

	isBin := IsLikelyBinary(localBytes) || IsLikelyBinary(remoteBytes)
	var remoteSHA string
	if remoteExists {
		sum := sha256.Sum256(remoteBytes)
		remoteSHA = hex.EncodeToString(sum[:])
	}

	localText := ""
	remoteText := ""
	if !isBin {
		localText = string(localBytes)
		remoteText = string(remoteBytes)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"path":           relPath,
		"mode":           mode,
		"local_exists":   localExists,
		"remote_exists":  remoteExists,
		"has_backup":     hasBackup,
		"is_binary":      isBin,
		"local_content":  localText,
		"remote_content": remoteText,
		"local_sha256":   localSHA,
		"remote_sha256":  remoteSHA,
		"remote_path":    sharedFile,
	})
}

// PUT /api/deployments/{id}/shared-file
func (s *Server) handleWriteDeploymentSharedFile(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if !s.checkLocalHostAllowed(w, dep.HostID) {
		return
	}
	var body struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		Backup  *bool  `json:"backup"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSharedInspectBytes+65536)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	relPath, err := cleanSharedRelPath(body.Path)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	host, err := s.Store.GetHost(dep.HostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}

	target, release, err := s.acquireDeploymentTarget(r.Context(), host)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	depDir := dep.EffectiveRemoteDir()
	sharedFile := path.Join(depDir, "shared", relPath)
	doBackup := body.Backup == nil || *body.Backup
	stamp := time.Now().Format("20060102-150405")

	if doBackup {
		bakScript := fmt.Sprintf(`if [ -f %s ]; then cp -p %s %s 2>/dev/null || true; cp -p %s %s 2>/dev/null || true; fi`,
			sshkit.ShellQuote(sharedFile),
			sshkit.ShellQuote(sharedFile), sshkit.ShellQuote(sharedFile+".bak"),
			sshkit.ShellQuote(sharedFile), sshkit.ShellQuote(sharedFile+".bak-"+stamp))
		_, _ = runDepTargetScript(target, depDir, bakScript)
	}

	if err := target.WriteRemoteFileSudo(sharedFile, body.Content, "0644"); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	// Ensure active release links to shared/<relPath> if current/ already exists
	if dep.ProcessMode != "legacy" {
		runUser := dep.RunUser
		if runUser == "" {
			runUser = host.Username
		}
		linkScript := fmt.Sprintf(`set -e
cur=%s
if [ -d "$cur" ]; then
  cur_real=$(cd "$cur" && pwd -P)
  rel_t="$cur_real/"%s
  if [ -L "$rel_t" ] || [ -f "$rel_t" ] || [ ! -e "$rel_t" ]; then
    rm -f "$rel_t"
    mkdir -p "$(dirname "$rel_t")"
    ln -s %s "$rel_t"
  fi
fi
`, sshkit.ShellQuote(path.Join(depDir, "current")), sshkit.ShellQuote(relPath), sshkit.ShellQuote(sharedFile))
		if !(target.IsLocal() && sshkit.IsLocalPathUserWritable(depDir)) && runUser != "" {
			linkScript += fmt.Sprintf("chown -h %s:%s %s 2>/dev/null || chown %s %s 2>/dev/null || true\n",
				sshkit.ShellQuote(runUser), sshkit.ShellQuote(runUser), sshkit.ShellQuote(sharedFile),
				sshkit.ShellQuote(runUser), sshkit.ShellQuote(sharedFile))
		}
		_, _ = runDepTargetScript(target, depDir, linkScript)
	}

	sum := sha256.Sum256([]byte(body.Content))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"path":        relPath,
		"remote_path": sharedFile,
		"sha256":      hex.EncodeToString(sum[:]),
	})
}

// handleDeploymentSharedAction 接收 w（http.ResponseWriter，响应端）与 r（*http.Request，实例与共享路径操作）。
// 无返回值。将参数、临时归档、传输及目标操作错误写入 HTTP 响应。
func (s *Server) handleDeploymentSharedAction(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if !s.checkLocalHostAllowed(w, dep.HostID) {
		return
	}
	var body struct {
		Path    string `json:"path"`
		Action  string `json:"action"` // fill_missing | reinit | push_config | restore_backup
		Confirm bool   `json:"confirm"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	relPath, err := cleanSharedRelPath(body.Path)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	proj, _ := s.Store.GetProject(dep.ProjectID)
	host, err := s.Store.GetHost(dep.HostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}

	target, release, err := s.acquireDeploymentTarget(r.Context(), host)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	depDir := dep.EffectiveRemoteDir()
	sharedTarget := path.Join(depDir, "shared", relPath)
	bakTarget := sharedTarget + ".bak"
	stamp := time.Now().Format("20060102-150405")

	switch body.Action {
	case "restore_backup":
		script := fmt.Sprintf(`set -e
if [ ! -e %s ]; then
  echo "未找到备份路径: %s" >&2
  exit 1
fi
if [ -d %s ]; then
  rm -rf %s
  cp -a %s %s
else
  mkdir -p %s
  cp -p %s %s
fi
`, sshkit.ShellQuote(bakTarget), sshkit.ShellQuote(bakTarget),
			sshkit.ShellQuote(bakTarget), sshkit.ShellQuote(sharedTarget), sshkit.ShellQuote(bakTarget), sshkit.ShellQuote(sharedTarget),
			sshkit.ShellQuote(path.Dir(sharedTarget)), sshkit.ShellQuote(bakTarget), sshkit.ShellQuote(sharedTarget))
		if out, err := runDepTargetScript(target, depDir, script); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("恢复 .bak 备份失败: %w (%s)", err, strings.TrimSpace(out)))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"message": fmt.Sprintf("已从 shared/%s.bak 恢复到 shared/%s", relPath, relPath),
		})
		return

	case "push_config", "fill_missing", "reinit":
		if body.Action == "reinit" && !body.Confirm {
			writeErr(w, http.StatusBadRequest, errors.New("强制重新初始化需要二次确认 (confirm=true)"))
			return
		}
		localAbs, localExists, localIsDir := resolveLocalProjectPath(proj, relPath)
		if !localExists {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("本地项目中不存在路径 %s，无法上传", relPath))
			return
		}
		if body.Action == "push_config" && localIsDir {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("路径 %s 是目录，请使用「补充缺失文件」或「重新初始化」", relPath))
			return
		}

		// 打包器独占创建输出文件。每次请求只预留私有目录，避免同名覆盖，也不提前占用输出路径。
		tmpDir, err := os.MkdirTemp("", "dashbord-shared-sync-*")
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		defer os.RemoveAll(tmpDir)
		tmpTarPath := filepath.Join(tmpDir, "payload.tar.gz")

		targetMap := "."
		if !localIsDir {
			targetMap = path.Base(relPath)
		}
		var ignores []string
		if proj != nil {
			ignores = proj.IgnorePatterns
		}
		_, fileCount, err := deployer.PackMappingsToTarGz("", []deploymodel.ArtifactMapping{{Source: localAbs, Target: targetMap}}, ignores, tmpTarPath)
		if err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("打包本地路径 %s 失败: %w", relPath, err))
			return
		}

		stageDir := fmt.Sprintf("/tmp/dashbord-sact-%s", uuid.NewString()[:8])
		remoteTar := path.Join(stageDir, "payload.tar.gz")
		remoteExtract := path.Join(stageDir, "extracted")
		defer func() {
			_, _ = target.Run("rm -rf " + sshkit.ShellQuote(stageDir))
		}()

		if err := target.UploadFile(r.Context(), tmpTarPath, remoteTar, nil); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("传输文件至目标机器失败: %w", err))
			return
		}

		runUser := dep.RunUser
		if runUser == "" {
			runUser = host.Username
		}
		chownSnippet := ""
		if !(target.IsLocal() && sshkit.IsLocalPathUserWritable(depDir)) && runUser != "" {
			chownSnippet = fmt.Sprintf("chown -R %s:%s %s 2>/dev/null || chown -R %s %s 2>/dev/null || true",
				sshkit.ShellQuote(runUser), sshkit.ShellQuote(runUser), sshkit.ShellQuote(sharedTarget),
				sshkit.ShellQuote(runUser), sshkit.ShellQuote(sharedTarget))
		}

		var applyScript string
		var doneMsg string
		if !localIsDir {
			extractedFile := path.Join(remoteExtract, path.Base(relPath))
			switch body.Action {
			case "fill_missing":
				applyScript = fmt.Sprintf(`set -e
mkdir -p %s %s
tar -xzf %s -C %s
if [ ! -e %s ]; then
  cp -p %s %s
fi
%s
`, sshkit.ShellQuote(remoteExtract), sshkit.ShellQuote(path.Dir(sharedTarget)),
					sshkit.ShellQuote(remoteTar), sshkit.ShellQuote(remoteExtract),
					sshkit.ShellQuote(sharedTarget), sshkit.ShellQuote(extractedFile), sshkit.ShellQuote(sharedTarget),
					chownSnippet)
				doneMsg = fmt.Sprintf("已检查并补齐文件 shared/%s", relPath)
			default: // push_config or reinit on a single file
				applyScript = fmt.Sprintf(`set -e
mkdir -p %s %s
tar -xzf %s -C %s
if [ -f %s ]; then
  cp -p %s %s 2>/dev/null || true
  cp -p %s %s 2>/dev/null || true
fi
cp -p %s %s
%s
`, sshkit.ShellQuote(remoteExtract), sshkit.ShellQuote(path.Dir(sharedTarget)),
					sshkit.ShellQuote(remoteTar), sshkit.ShellQuote(remoteExtract),
					sshkit.ShellQuote(sharedTarget),
					sshkit.ShellQuote(sharedTarget), sshkit.ShellQuote(bakTarget),
					sshkit.ShellQuote(sharedTarget), sshkit.ShellQuote(sharedTarget+".bak-"+stamp),
					sshkit.ShellQuote(extractedFile), sshkit.ShellQuote(sharedTarget),
					chownSnippet)
				doneMsg = fmt.Sprintf("已备份 .bak 并将本地最新文件同步至 shared/%s", relPath)
			}
		} else {
			if body.Action == "fill_missing" {
				applyScript = fmt.Sprintf(`set -e
mkdir -p %s %s
tar -xzf %s -C %s
rm -f %s/.manifest.json
(
  cd %s
  find . -type d -exec mkdir -p %s/"{}" \;
  find . -type f | while IFS= read -r rel_f; do
    [ -e %s/"$rel_f" ] || cp -p "$rel_f" %s/"$rel_f"
  done
)
%s
`, sshkit.ShellQuote(remoteExtract), sshkit.ShellQuote(sharedTarget),
					sshkit.ShellQuote(remoteTar), sshkit.ShellQuote(remoteExtract),
					sshkit.ShellQuote(remoteExtract),
					sshkit.ShellQuote(remoteExtract), sshkit.ShellQuote(sharedTarget),
					sshkit.ShellQuote(sharedTarget), sshkit.ShellQuote(sharedTarget),
					chownSnippet)
				doneMsg = fmt.Sprintf("已从本地补齐缺失的初始化文件至 shared/%s（不覆盖已有文件，扫描 %d 项）", relPath, fileCount)
			} else { // reinit directory
				applyScript = fmt.Sprintf(`set -e
mkdir -p %s %s
tar -xzf %s -C %s
rm -f %s/.manifest.json
if [ -e %s ]; then
  rm -rf %s
  mv %s %s
fi
mkdir -p %s
cp -a %s/. %s/
%s
`, sshkit.ShellQuote(remoteExtract), sshkit.ShellQuote(path.Dir(sharedTarget)),
					sshkit.ShellQuote(remoteTar), sshkit.ShellQuote(remoteExtract),
					sshkit.ShellQuote(remoteExtract),
					sshkit.ShellQuote(sharedTarget),
					sshkit.ShellQuote(bakTarget), sshkit.ShellQuote(sharedTarget), sshkit.ShellQuote(bakTarget),
					sshkit.ShellQuote(sharedTarget),
					sshkit.ShellQuote(remoteExtract), sshkit.ShellQuote(sharedTarget),
					chownSnippet)
				doneMsg = fmt.Sprintf("已将原目录备份至 shared/%s.bak，并重新初始化 shared/%s（共 %d 个文件）", relPath, relPath, fileCount)
			}
		}

		// Ensure symlink in current/<relPath> if current exists and is not legacy
		if dep.ProcessMode != "legacy" {
			applyScript += fmt.Sprintf(`
cur=%s
if [ -d "$cur" ]; then
  cur_real=$(cd "$cur" && pwd -P)
  rel_t="$cur_real/"%s
  if [ -L "$rel_t" ] || [ ! -e "$rel_t" ]; then
    rm -f "$rel_t"
    mkdir -p "$(dirname "$rel_t")"
    ln -s %s "$rel_t"
  fi
fi
`, sshkit.ShellQuote(path.Join(depDir, "current")), sshkit.ShellQuote(relPath), sshkit.ShellQuote(sharedTarget))
		}

		if out, err := runDepTargetScript(target, depDir, applyScript); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("执行操作失败: %w (%s)", err, strings.TrimSpace(out)))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"message":    doneMsg,
			"file_count": fileCount,
		})
		return

	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("未知的操作类型: %s", body.Action))
	}
}
