package deployer

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"

	"dashbord/modules/deploy/monitor"
	"dashbord/modules/deploy/records"
	deploystore "dashbord/modules/deploy/store"
	"dashbord/modules/hostkit/caddy"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/hostkit/svcmgr"
)

// Engine 编排部署与本地产物管理，使用项目级使用计数保护跨实例传输。
type Engine struct {
	archiveMu      sync.Mutex
	activeProjects map[string]int
	pendingPrune   map[string]bool // 只有归档成功的项目在最后一次释放时回收
	Store          records.Records
	ArtifactsDir   string
	// BuildGuard, when set, must return nil before a local build runs (server profile: local builds
	// execute commands on the server and need the deploy.build capability).
	BuildGuard func() error
	// LocalGuard, when set, must return nil before any __local__ deployment runs (server profile:
	// local deployments execute commands/processes on the server and need the local.services capability).
	LocalGuard func() error
	// ProcessCtrl manages process_mode="process" instances on __local__ via localsvc; falls back to
	// monitor.GetLocalProcessController() when nil.
	ProcessCtrl monitor.LocalProcessController

	busyMu sync.Mutex
	busy   map[string]bool // deployment IDs with a deploy/rollback in progress
}

func (e *Engine) processCtrl() monitor.LocalProcessController {
	if e.ProcessCtrl != nil {
		return e.ProcessCtrl
	}
	return monitor.GetLocalProcessController()
}

func runDirScript(client sshkit.Target, depDir, script string) (string, error) {
	if client.IsLocal() && sshkit.IsLocalPathUserWritable(depDir) {
		return client.Run(script)
	}
	return client.RunSudo(script)
}

func runDirStream(ctx context.Context, client sshkit.Target, depDir, script string, onLine func(string)) (string, error) {
	if client.IsLocal() && sshkit.IsLocalPathUserWritable(depDir) {
		var combined strings.Builder
		var mu sync.Mutex
		err := client.RunStream(ctx, script, func(line string) {
			mu.Lock()
			combined.WriteString(line)
			combined.WriteByte('\n')
			mu.Unlock()
			if onLine != nil {
				onLine(line)
			}
		})
		return combined.String(), err
	}
	return client.RunSudoStream(ctx, script, onLine)
}

func runDockerScript(client sshkit.Target, script string) (string, error) {
	if client.IsLocal() && !sshkit.LocalDockerNeedsSudo(client) {
		return client.Run(script)
	}
	return client.RunSudo(script)
}

func runDockerStream(ctx context.Context, client sshkit.Target, script string, onLine func(string)) (string, error) {
	if client.IsLocal() && !sshkit.LocalDockerNeedsSudo(client) {
		var combined strings.Builder
		var mu sync.Mutex
		err := client.RunStream(ctx, script, func(line string) {
			mu.Lock()
			combined.WriteString(line)
			combined.WriteByte('\n')
			mu.Unlock()
			if onLine != nil {
				onLine(line)
			}
		})
		return combined.String(), err
	}
	return client.RunSudoStream(ctx, script, onLine)
}

// ErrDeploymentBusy is returned when another deploy or rollback is already running for the same instance.
var ErrDeploymentBusy = errors.New("该部署实例正在执行另一个发布/回滚任务，请等待其完成后再试")

// lockDeployment guarantees at most one deploy/rollback per instance at a time, so concurrent runs
// never race on the same `current` symlink, systemd unit or container.
func (e *Engine) lockDeployment(id string) (func(), error) {
	e.busyMu.Lock()
	defer e.busyMu.Unlock()
	if e.busy == nil {
		e.busy = make(map[string]bool)
	}
	if e.busy[id] {
		return nil, ErrDeploymentBusy
	}
	e.busy[id] = true
	return func() {
		e.busyMu.Lock()
		delete(e.busy, id)
		e.busyMu.Unlock()
	}, nil
}

// uniqueReleaseName derives the remote release directory name from the artifact version plus a random
// suffix, so redeploying the same artifact (or two builds in the same second) never reuses a directory
// that `current` may still point at.
func uniqueReleaseName(artifactVersion string) string {
	return artifactVersion + "-" + uuid.NewString()[:6]
}

// localShell picks the shell used for local build commands: $SHELL when it is zsh/bash/sh-compatible,
// otherwise the first of zsh, bash, sh found on this machine (fish etc. cannot run POSIX snippets).
func localShell() string {
	if sh := os.Getenv("SHELL"); sh != "" {
		switch filepath.Base(sh) {
		case "zsh", "bash", "sh", "dash", "ksh":
			if _, err := os.Stat(sh); err == nil {
				return sh
			}
		}
	}
	for _, name := range []string{"zsh", "bash", "sh"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return "/bin/sh"
}

type LogEvent struct {
	Timestamp string `json:"timestamp"`
	Stage     string `json:"stage"`
	Message   string `json:"message"`
	Progress  int    `json:"progress,omitempty"`
}

type DeployOptions struct {
	ArtifactID       string   `json:"artifact_id"`        // Deploy from existing local archived artifact
	BuildNow         bool     `json:"build_now"`          // Run local build/pack + archive before deploying
	SkipBuild        bool     `json:"skip_build"`         // Skip running project.BuildCommand and directly sync local files/folders
	Incremental      bool     `json:"incremental"`        // Incremental delta upload
	OverridePath     string   `json:"override_path"`      // Optional ad-hoc local folder or file to deploy directly without manual compression
	OverrideConfigs  []string `json:"override_configs"`   // Protected config paths explicitly selected to overwrite remote (auto .bak)
	FillMissingPaths []string `json:"fill_missing_paths"` // Seed-once paths whose missing files should be replenished from local
	ReinitPaths      []string `json:"reinit_paths"`       // Seed-once paths explicitly confirmed for .bak backup + re-initialization
	Notes            string   `json:"notes"`
	Action           string   `json:"action"` // deploy | config_sync
}

type BuildOptions struct {
	TargetArch   string // platform key: "amd64" / "arm64" (Linux) or "darwin/arm64"; see model.SplitPlatform
	Notes        string
	SkipBuild    bool
	OverridePath string
	ExtraIgnores []string // already-initialized seed_once / protected_config paths skipped before packing
}

// BuildAndArchive executes the project's local build command (unless skipped or empty), collects files according to
// ArtifactMappings (supporting cross-folder paths & ignore rules), builds a versioned .tar.gz with
// .manifest.json inside ~/.dashbord/artifacts/<project_id>/, and registers it in SQLite.
func (e *Engine) BuildAndArchive(ctx context.Context, project *model.Project, targetArch, notes string, onLog func(stage, msg string)) (*model.Artifact, error) {
	return e.BuildAndArchiveWithOptions(ctx, project, BuildOptions{
		TargetArch: targetArch,
		Notes:      notes,
	}, onLog)
}

func (e *Engine) BuildAndArchiveWithOptions(ctx context.Context, project *model.Project, opts BuildOptions, onLog func(stage, msg string)) (*model.Artifact, error) {
	logf := func(stage, format string, args ...any) {
		if onLog != nil {
			onLog(stage, fmt.Sprintf(format, args...))
		}
	}

	if e.BuildGuard != nil {
		if err := e.BuildGuard(); err != nil {
			return nil, err
		}
	}
	targetOS, targetArch := model.SplitPlatform(opts.TargetArch)

	overridePath := expandHome(strings.TrimSpace(opts.OverridePath))
	workDir := expandHome(strings.TrimSpace(project.LocalDir))

	var workDirIsFile bool
	var workDirInfo os.FileInfo
	if overridePath != "" {
		if _, err := os.Stat(overridePath); err != nil {
			return nil, fmt.Errorf("指定的本机路径不存在或不可访问: %s", overridePath)
		}
	} else if workDir != "" {
		st, err := os.Stat(workDir)
		if err != nil {
			return nil, fmt.Errorf("本地项目路径不存在或不可访问: %s", workDir)
		}
		workDirInfo = st
		workDirIsFile = !st.IsDir()
	}

	// Step 1: Run local build command if configured and not skipped
	if !opts.SkipBuild && overridePath == "" && strings.TrimSpace(project.BuildCommand) != "" {
		cmdWorkDir := workDir
		if workDirIsFile {
			cmdWorkDir = filepath.Dir(workDir)
		}
		logf("build", "开始在本地目录 %s 执行构建 (TARGET_OS=%s, TARGET_ARCH=%s)...", cmdWorkDir, targetOS, targetArch)
		logf("build", "$ %s", project.BuildCommand)

		// Load the user's shell profile and common toolchain paths (macOS + Linux) so pnpm/nvm/go/cargo/uv work reliably.
		shell := localShell()
		var profile string
		switch filepath.Base(shell) {
		case "zsh":
			profile = `[ -f "$HOME/.zprofile" ] && source "$HOME/.zprofile" 2>/dev/null || true
[ -f "$HOME/.zshrc" ] && source "$HOME/.zshrc" 2>/dev/null || true
`
		case "bash":
			profile = `[ -f "$HOME/.bash_profile" ] && source "$HOME/.bash_profile" 2>/dev/null || true
[ -f "$HOME/.bashrc" ] && source "$HOME/.bashrc" 2>/dev/null || true
`
		default:
			profile = `[ -f "$HOME/.profile" ] && . "$HOME/.profile" 2>/dev/null || true
`
		}
		wrappedCmd := profile + `export PATH="$HOME/Library/pnpm:$HOME/.local/share/pnpm:/opt/homebrew/bin:/usr/local/bin:$HOME/.local/bin:$HOME/go/bin:$HOME/.cargo/bin:$PATH"
` + project.BuildCommand

		cmd := exec.CommandContext(ctx, shell, "-c", wrappedCmd)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error {
			if cmd.Process != nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
				return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
			return nil
		}
		if cmdWorkDir != "" {
			cmd.Dir = cmdWorkDir
		}
		cmd.Env = append(os.Environ(),
			"TARGET_OS="+targetOS,
			"TARGET_ARCH="+targetArch,
		)

		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		stderr, err := cmd.StderrPipe()
		if err != nil {
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, fmt.Errorf("启动本地构建命令失败: %w", err)
		}

		var tailMu sync.Mutex
		var tailLines []string
		var wg sync.WaitGroup
		pipeReader := func(r io.Reader) {
			defer wg.Done()
			sc := bufio.NewScanner(r)
			sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
			for sc.Scan() {
				line := sc.Text()
				logf("build", "%s", line)
				tailMu.Lock()
				tailLines = append(tailLines, line)
				if len(tailLines) > 12 {
					tailLines = tailLines[len(tailLines)-12:]
				}
				tailMu.Unlock()
			}
		}
		wg.Add(2)
		go pipeReader(stdout)
		go pipeReader(stderr)
		wg.Wait()

		if err := cmd.Wait(); err != nil {
			detail := strings.TrimSpace(strings.Join(tailLines, "\n"))
			if detail != "" {
				return nil, fmt.Errorf("本地构建失败 (%v):\n%s", err, detail)
			}
			return nil, fmt.Errorf("本地构建失败: %w", err)
		}
		logf("build", "本地构建成功")
	} else {
		logf("pack", "已跳过本地构建命令，直接收集本机文件/目录准备传输（无需手动压缩）...")
	}

	// Step 2: Package mapped files into ~/.dashbord/artifacts/<project_id>/<version>.tar.gz (transparent transport archive)
	version := time.Now().Format("20060102-150405")
	projArtDir := filepath.Join(e.ArtifactsDir, project.ID)
	if err := os.MkdirAll(projArtDir, 0o755); err != nil {
		return nil, err
	}
	artID := uuid.NewString()
	archivePath := filepath.Join(projArtDir, fmt.Sprintf("%s-%s.tar.gz", version, artID[:8]))

	var mappings []model.ArtifactMapping
	packWorkDir := workDir
	if overridePath != "" {
		st, err := os.Stat(overridePath)
		if err != nil {
			return nil, err
		}
		target := "."
		execFlag := false
		if !st.IsDir() {
			target = filepath.Base(overridePath)
			execFlag = project.ServiceType == "binary" || st.Mode().Perm()&0o111 != 0
		}
		mappings = []model.ArtifactMapping{{Source: overridePath, Target: target, Executable: execFlag}}
		packWorkDir = ""
	} else if workDirIsFile {
		base := filepath.Base(workDir)
		defaultExec := project.ServiceType == "binary" || (workDirInfo != nil && workDirInfo.Mode().Perm()&0o111 != 0)
		if len(project.ArtifactMappings) == 0 {
			mappings = []model.ArtifactMapping{{Source: workDir, Target: base, Executable: defaultExec}}
			packWorkDir = ""
		} else {
			mappings = make([]model.ArtifactMapping, 0, len(project.ArtifactMappings))
			for _, m := range project.ArtifactMappings {
				src := strings.TrimSpace(m.Source)
				tgt := strings.TrimSpace(m.Target)
				if src == "" || src == "." {
					m.Source = workDir
					if tgt == "" || tgt == "." {
						m.Target = base
					}
					if defaultExec {
						m.Executable = true
					}
				}
				mappings = append(mappings, m)
			}
			packWorkDir = filepath.Dir(workDir)
		}
	} else {
		mappings = project.ArtifactMappings
		if len(mappings) == 0 && workDir != "" {
			mappings = []model.ArtifactMapping{{Source: ".", Target: "."}}
		}
	}
	if len(mappings) == 0 {
		return nil, fmt.Errorf("未配置本地项目目录或文件映射清单")
	}

	allIgnores := make([]string, 0, len(project.IgnorePatterns)+len(opts.ExtraIgnores))
	allIgnores = append(allIgnores, project.IgnorePatterns...)
	allIgnores = append(allIgnores, opts.ExtraIgnores...)

	if len(opts.ExtraIgnores) > 0 {
		logf("pack", "远端已初始化，本次本地打包自动跳过 %d 项受保护配置/初始化路径: %s", len(opts.ExtraIgnores), strings.Join(opts.ExtraIgnores, ", "))
	}
	if len(project.IgnorePatterns) > 0 {
		logf("pack", "正在读取本机文件并快速压缩打包（已排除 %d 条忽略规则：%s）...", len(project.IgnorePatterns), strings.Join(project.IgnorePatterns, ", "))
	} else {
		logf("pack", "正在读取本机文件并快速压缩打包（远端会自动解压为普通目录/文件）...")
	}
	manifest, fileCount, ignoredCount, err := packMappingsToTarGz(packWorkDir, mappings, allIgnores, archivePath)
	if err != nil {
		_ = os.Remove(archivePath)
		return nil, fmt.Errorf("收集本机文件失败: %w", err)
	}

	stat, err := os.Stat(archivePath)
	if err != nil {
		return nil, err
	}
	archiveHash, _ := fileSHA256(archivePath)
	gitCommit := ""
	if !workDirIsFile {
		gitCommit = detectGitCommit(workDir)
	}

	arch := model.JoinPlatform(targetOS, targetArch)
	if project.ServiceType == "frontend" || project.ServiceType == "script" || project.ServiceType == "docker" {
		arch = "any"
	}
	notes := opts.Notes
	if notes == "" && overridePath != "" {
		notes = "直接导入本机路径: " + overridePath
	}

	artifact, err := e.archive(project, model.Artifact{
		ID:         artID,
		ProjectID:  project.ID,
		Version:    version,
		Arch:       arch,
		SourceType: "build",
		FilePath:   archivePath,
		SizeBytes:  stat.Size(),
		SHA256:     archiveHash,
		Manifest:   manifest,
		GitCommit:  gitCommit,
		Notes:      notes,
	})
	if err != nil {
		return nil, err
	}

	if ignoredCount > 0 {
		logf("pack", "已归档到本地仓库：%s（共 %d 个文件，已忽略跳过 %d 项，传输包大小 %s）", version, fileCount, ignoredCount, formatBytes(stat.Size()))
	} else {
		logf("pack", "已归档到本地仓库：%s（共 %d 个文件，传输包大小 %s）", version, fileCount, formatBytes(stat.Size()))
	}
	return artifact, nil
}

// SaveUploadedArtifact normalizes a user-uploaded file (.tar.gz / .zip / single binary) into the local artifact repo.
func (e *Engine) SaveUploadedArtifact(project *model.Project, filename string, r io.Reader, arch, notes string) (*model.Artifact, error) {
	tmpDir, err := os.MkdirTemp("", "dashbord-upload-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	rawPath := filepath.Join(tmpDir, filepath.Base(filename))
	f, err := os.Create(rawPath)
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(f, r); err != nil {
		_ = f.Close()
		return nil, err
	}
	_ = f.Close()

	extractDir := filepath.Join(tmpDir, "extracted")
	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		return nil, err
	}

	lower := strings.ToLower(filename)
	switch {
	case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
		if err := extractTarGzLocal(rawPath, extractDir); err != nil {
			return nil, fmt.Errorf("解压 tar.gz 失败: %w", err)
		}
	case strings.HasSuffix(lower, ".zip"):
		if err := extractZipLocal(rawPath, extractDir); err != nil {
			return nil, fmt.Errorf("解压 zip 失败: %w", err)
		}
	default:
		// Treat as a single executable/file
		dst := filepath.Join(extractDir, filepath.Base(filename))
		if err := os.Rename(rawPath, dst); err != nil {
			return nil, err
		}
		if project.ServiceType == "binary" {
			_ = os.Chmod(dst, 0o755)
		}
	}

	version := time.Now().Format("20060102-150405")
	projArtDir := filepath.Join(e.ArtifactsDir, project.ID)
	if err := os.MkdirAll(projArtDir, 0o755); err != nil {
		return nil, err
	}
	artID := uuid.NewString()
	archivePath := filepath.Join(projArtDir, fmt.Sprintf("%s-%s.tar.gz", version, artID[:8]))

	manifest, _, err := PackMappingsToTarGz(extractDir, []model.ArtifactMapping{{Source: ".", Target: "."}}, nil, archivePath)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(archivePath)
	if err != nil {
		return nil, err
	}
	sha, _ := fileSHA256(archivePath)
	if arch == "" {
		arch = "any"
	}
	if notes == "" {
		notes = "手动上传: " + filename
	}

	return e.archive(project, model.Artifact{
		ID:         artID,
		ProjectID:  project.ID,
		Version:    version,
		Arch:       arch,
		SourceType: "upload",
		FilePath:   archivePath,
		SizeBytes:  st.Size(),
		SHA256:     sha,
		Manifest:   manifest,
		Notes:      notes,
	})
}

// Deploy executes the full atomic deployment pipeline (build or select artifact -> incremental delta transfer ->
// release activation -> config isolation -> process/systemd/docker/legacy/Caddy -> health check -> prune old releases).
func (e *Engine) Deploy(ctx context.Context, deploymentID string, opts DeployOptions, onLog func(stage, msg string)) (*model.Release, error) {
	unlock, err := e.lockDeployment(deploymentID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	dep, err := e.Store.GetDeployment(deploymentID)
	if err != nil {
		return nil, err
	}
	if model.IsLocalHostID(dep.HostID) && e.LocalGuard != nil {
		if err := e.LocalGuard(); err != nil {
			return nil, err
		}
	}
	proj, err := e.Store.GetProject(dep.ProjectID)
	if err != nil {
		return nil, err
	}
	// 同一项目可并发部署到多台主机，最后一个实例结束后再回收旧包。
	defer e.retainProject(proj)()
	host, err := e.Store.GetHost(dep.HostID)
	if err != nil {
		return nil, err
	}
	depDir := dep.EffectiveRemoteDir()

	action := opts.Action
	if action == "" {
		action = "deploy"
	}

	var logBuf strings.Builder
	var logMu sync.Mutex
	emit := func(stage, format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		line := fmt.Sprintf("[%s] [%s] %s", time.Now().Format("15:04:05"), stage, msg)
		logMu.Lock()
		logBuf.WriteString(line)
		logBuf.WriteByte('\n')
		logMu.Unlock()
		if onLog != nil {
			onLog(stage, msg)
		}
	}

	relVersion := time.Now().Format("20060102-150405")
	rel, err := e.Store.CreateRelease(model.Release{
		DeploymentID: dep.ID,
		ArtifactID:   opts.ArtifactID,
		Version:      relVersion,
		Action:       action,
		Status:       "running",
	})
	if err != nil {
		return nil, err
	}

	finishFail := func(err error) (*model.Release, error) {
		emit("error", "部署失败: %v", err)
		_ = e.Store.FinishRelease(rel.ID, "failed", logBuf.String())
		return rel, err
	}

	var client sshkit.Target
	defer func() {
		if client != nil {
			_ = client.Close()
		}
	}()

	connectTarget := func() (sshkit.Target, error) {
		if model.IsLocalHostID(dep.HostID) {
			emit("local", "准备部署到本机目标 (%s -> %s, 托管模式: %s)...", host.OSInfo, depDir, dep.ProcessMode)
		} else if len(host.JumpChain) > 0 {
			hops := make([]string, 0, len(host.JumpChain))
			for _, j := range host.JumpChain {
				hops = append(hops, j.Name)
			}
			emit("ssh", "正在经跳板机 [%s] 连接目标机器 %s (%s@%s:%d)...", strings.Join(hops, " -> "), host.Name, host.Username, host.Host, host.Port)
		} else {
			emit("ssh", "正在连接目标机器 %s (%s@%s:%d)...", host.Name, host.Username, host.Host, host.Port)
		}
		return sshkit.ConnectTarget(ctx, host, 15*time.Second)
	}

	// Step 1: Resolve artifact (unless config_sync only, legacy, or docker pure-image mode)
	var artifact *model.Artifact
	effectiveRules := deploystore.EffectiveSharedPaths(proj, dep)
	isDockerImageOnly := dep.ProcessMode == "docker" && (dep.DockerConfig.DeployMode == "image" || (dep.DockerConfig.DeployMode == "" && strings.TrimSpace(dep.DockerConfig.Image) != "" && strings.TrimSpace(proj.LocalDir) == ""))
	if action != "config_sync" && dep.ProcessMode != "legacy" && !isDockerImageOnly {
		if opts.ArtifactID != "" && !opts.BuildNow {
			artifact, err = e.Store.GetArtifact(opts.ArtifactID)
			if err != nil {
				return finishFail(fmt.Errorf("找不到指定的本地产物包: %w", err))
			}
			relVersion = uniqueReleaseName(artifact.Version)
			emit("artifact", "选用本地产物库版本: %s (%s)", artifact.Version, formatBytes(artifact.SizeBytes))
		} else {
			var extraIgnores []string
			if len(effectiveRules) > 0 {
				probeClient, pErr := connectTarget()
				if pErr != nil {
					return finishFail(pErr)
				}
				targetState := ProbeTargetSharedState(probeClient, dep, effectiveRules)
				extraIgnores = ComputePrePackExtraIgnores(effectiveRules, targetState, opts)
				hasBuildCmd := !opts.SkipBuild && strings.TrimSpace(opts.OverridePath) == "" && strings.TrimSpace(proj.BuildCommand) != ""
				if hasBuildCmd && !probeClient.IsLocal() {
					// Close before a potentially multi-minute local build so strict NATs never drop an idle SSH socket.
					_ = probeClient.Close()
				} else {
					client = probeClient
				}
			}

			artifact, err = e.BuildAndArchiveWithOptions(ctx, proj, BuildOptions{
				TargetArch:   host.TargetPlatform(),
				Notes:        opts.Notes,
				SkipBuild:    opts.SkipBuild,
				OverridePath: opts.OverridePath,
				ExtraIgnores: extraIgnores,
			}, func(stage, msg string) {
				emit(stage, "%s", msg)
			})
			if err != nil {
				return finishFail(err)
			}
			relVersion = uniqueReleaseName(artifact.Version)
			rel.ArtifactID = artifact.ID
		}
	} else if isDockerImageOnly {
		if img := strings.TrimSpace(dep.DockerConfig.Image); img != "" {
			emit("docker", "Docker 镜像部署模式，跳过本地构建与文件上传，目标镜像: %s", img)
		}
	} else if dep.CurrentRelease != "" {
		relVersion = dep.CurrentRelease
	}

	// Step 2: Connect target if not already connected during pre-build probe
	if client == nil {
		client, err = connectTarget()
		if err != nil {
			return finishFail(err)
		}
	}

	// Step 3: File transfer + release extraction (SSH stream upload + incremental reuse when enabled)
	if artifact != nil {
		if err := e.transferAndExtract(ctx, client, dep, proj, artifact, relVersion, opts.Incremental, emit); err != nil {
			return finishFail(err)
		}
	} else {
		// Ensure shared dir exists for config sync / docker image mode
		_, err := runDirScript(client, depDir, fmt.Sprintf("mkdir -p %s/shared %s/releases", sshkit.ShellQuote(depDir), sshkit.ShellQuote(depDir)))
		if err != nil {
			return finishFail(err)
		}
	}

	// Step 4: Sync merged service-default + per-instance shared/.env, seed_once/protected_config paths, and inline config files
	if err := e.syncSharedConfigs(client, proj, dep, relVersion, artifact != nil, SharedSyncOptions{
		OverrideConfigs: opts.OverrideConfigs,
		ReinitPaths:     opts.ReinitPaths,
	}, emit); err != nil {
		return finishFail(err)
	}

	// Step 5: Optional post-extract hook (e.g. uv sync / npm ci)
	if artifact != nil && strings.TrimSpace(proj.PostExtractCmd) != "" {
		releaseDir := path.Join(depDir, "releases", relVersion)
		emit("hook", "执行部署后钩子命令...")
		hookScript := fmt.Sprintf("set -e\ncd %s\n%s\n", sshkit.ShellQuote(releaseDir), proj.PostExtractCmd)
		if _, err := runDirStream(ctx, client, depDir, hookScript, func(line string) { emit("hook", "%s", line) }); err != nil {
			return finishFail(fmt.Errorf("部署后钩子执行失败: %w", err))
		}
	}

	// Step 6: Atomic current symlink switch + ownership
	prevRelease := "" // release `current` pointed to before this deploy (target for auto-rollback)
	if artifact != nil {
		releaseDir := path.Join(depDir, "releases", relVersion)
		currentLink := path.Join(depDir, "current")
		runUser := dep.RunUser
		if runUser == "" {
			runUser = host.Username
		}
		emit("switch", "原子切换版本软链 current -> releases/%s...", relVersion)
		backupCurrent := currentLink + ".bak-" + relVersion

		var out string
		if client.IsLocal() && sshkit.IsLocalPathUserWritable(depDir) && (os.Geteuid() != 0 && (runUser == "" || runUser == host.Username)) {
			switchScript := fmt.Sprintf("set -e\nprev=$(readlink %s 2>/dev/null || true)\nif [ -e %s ] && [ ! -L %s ]; then\n  mv %s %s\nfi\nln -sfn %s %s\necho \"__DASHBORD_PREV__=$prev\"\n",
				sshkit.ShellQuote(currentLink),
				sshkit.ShellQuote(currentLink), sshkit.ShellQuote(currentLink),
				sshkit.ShellQuote(currentLink), sshkit.ShellQuote(backupCurrent),
				sshkit.ShellQuote(releaseDir), sshkit.ShellQuote(currentLink),
			)
			out, err = client.Run(switchScript)
		} else {
			switchScript := fmt.Sprintf("set -e\nprev=$(readlink %s 2>/dev/null || true)\nchown -R %s:%s %s 2>/dev/null || chown -R %s %s\nif [ -e %s ] && [ ! -L %s ]; then\n  mv %s %s\nfi\nln -sfn %s %s\necho \"__DASHBORD_PREV__=$prev\"\n",
				sshkit.ShellQuote(currentLink),
				sshkit.ShellQuote(runUser), sshkit.ShellQuote(runUser), sshkit.ShellQuote(depDir),
				sshkit.ShellQuote(runUser), sshkit.ShellQuote(depDir),
				sshkit.ShellQuote(currentLink), sshkit.ShellQuote(currentLink),
				sshkit.ShellQuote(currentLink), sshkit.ShellQuote(backupCurrent),
				sshkit.ShellQuote(releaseDir), sshkit.ShellQuote(currentLink),
			)
			out, err = client.RunSudo(switchScript)
		}
		if err != nil {
			return finishFail(fmt.Errorf("切换版本软链失败: %w (%s)", err, strings.TrimSpace(out)))
		}
		prevRelease = parsePrevRelease(out, path.Join(depDir, "releases"), relVersion)
	}

	// Step 7: Process activation (process / systemd / docker / legacy / static)
	if err := e.activateProcess(ctx, client, proj, dep, relVersion, action == "config_sync", emit); err != nil {
		return finishFail(err)
	}

	// Step 8: Caddy config apply if enabled
	if dep.CaddyEnabled {
		if err := caddy.Apply(client, dep, func(msg string) { emit("caddy", "%s", msg) }); err != nil {
			return finishFail(err)
		}
	}

	// Step 9: Post-deploy Health Check
	if err := e.runHealthCheck(ctx, client, dep, emit); err != nil {
		// Fetch tail of logs to help diagnose startup crash immediately
		if dep.ProcessMode == "process" {
			if ctrl := e.processCtrl(); ctrl != nil {
				if rc, lErr := ctrl.ProcessLogs(ctx, dep, false, 25); lErr == nil && rc != nil {
					raw, _ := io.ReadAll(io.LimitReader(rc, 16*1024))
					_ = rc.Close()
					if strings.TrimSpace(string(raw)) != "" {
						emit("health", "--- 最近本机进程启动日志 ---\n%s", strings.TrimSpace(string(raw)))
					}
				}
			}
		} else if dep.ProcessMode == "systemd" {
			if jOut, _ := client.RunSudo(svcmgr.LogsCmd(host, dep.ServiceName, 25, false)); strings.TrimSpace(jOut) != "" {
				emit("health", "--- 最近服务启动日志 ---\n%s", strings.TrimSpace(jOut))
			}
		} else if dep.ProcessMode == "docker" {
			cname := dep.EffectiveContainerName()
			var dLogCmd string
			if dep.DockerConfig.DeployMode == "compose" {
				dLogCmd = fmt.Sprintf("docker compose -p %s logs --tail 25 2>&1 || true", sshkit.ShellQuote(cname))
			} else {
				dLogCmd = fmt.Sprintf("docker logs --tail 25 %s 2>&1 || true", sshkit.ShellQuote(cname))
			}
			if dOut, _ := runDockerScript(client, dLogCmd); strings.TrimSpace(dOut) != "" {
				emit("health", "--- 最近容器启动日志 ---\n%s", strings.TrimSpace(dOut))
			}
		}
		if prevRelease != "" {
			if rbErr := e.autoRollback(ctx, client, proj, dep, prevRelease, emit); rbErr != nil {
				emit("rollback", "自动回滚到 %s 失败: %v", prevRelease, rbErr)
			} else {
				_ = e.Store.UpdateDeploymentRuntime(dep.ID, prevRelease, "running", fmt.Sprintf("新版本 %s 健康检查未通过，已自动回滚至 %s", relVersion, prevRelease), false)
				return finishFail(fmt.Errorf("健康检查未通过，已自动回滚至 %s: %w", prevRelease, err))
			}
		}
		_ = e.Store.UpdateDeploymentRuntime(dep.ID, relVersion, "failed", "健康检查未通过: "+err.Error(), true)
		return finishFail(err)
	}

	// Step 10: Prune old releases beyond KeepReleases (never removing the active release)
	if artifact != nil && proj.KeepReleases > 0 {
		pruneScript := fmt.Sprintf(`cd %s/releases 2>/dev/null || exit 0
ls -1dt */ 2>/dev/null | tail -n +%d | while IFS= read -r old_dir; do
  old_name=$(printf '%%s' "$old_dir" | sed 's:/$::')
  if [ -n "$old_name" ] && [ "$old_name" != %s ]; then
    rm -rf -- "$old_name"
  fi
done
`, sshkit.ShellQuote(depDir), proj.KeepReleases+1, sshkit.ShellQuote(relVersion))
		_, _ = runDirScript(client, depDir, pruneScript)
	}

	// Refresh status
	_, _ = monitor.CheckDeploymentWithController(ctx, e.Store, client, e.processCtrl(), dep)
	_ = e.Store.UpdateDeploymentRuntime(dep.ID, relVersion, "running", "部署成功 ("+relVersion+")", true)
	emit("done", "部署完成！当前生效版本：%s", relVersion)
	_ = e.Store.FinishRelease(rel.ID, "success", logBuf.String())
	rel.Status = "success"
	rel.Version = relVersion
	rel.LogOutput = logBuf.String()
	return rel, nil
}

// parsePrevRelease extracts the previous release name from the switch script output. It returns ""
// when there was no previous release, it lived outside <remote_dir>/releases, or it equals the new one.
func parsePrevRelease(out, releasesDir, newRelease string) string {
	for _, line := range strings.Split(out, "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "__DASHBORD_PREV__=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if v == "" || path.Dir(path.Clean(v)) != path.Clean(releasesDir) {
			return ""
		}
		name := path.Base(v)
		if name == newRelease {
			return ""
		}
		return name
	}
	return ""
}

// autoRollback points `current` back at prevRelease and restarts the process after a failed health check.
func (e *Engine) autoRollback(ctx context.Context, client sshkit.Target, proj *model.Project, dep *model.Deployment, prevRelease string, emit func(stage, format string, args ...any)) error {
	emit("rollback", "新版本健康检查未通过，正在自动回滚到上一个版本 %s...", prevRelease)
	depDir := dep.EffectiveRemoteDir()
	targetDir := path.Join(depDir, "releases", prevRelease)
	currentLink := path.Join(depDir, "current")
	curManifest := readTargetManifest(client, depDir, path.Join(currentLink, ".manifest.json"))
	targetManifest := readTargetManifest(client, depDir, path.Join(targetDir, ".manifest.json"))
	_ = e.preserveRuntimeFiles(ctx, client, proj, dep, curManifest, targetManifest, targetDir, emit)
	_ = e.syncSharedPaths(client, proj, dep, prevRelease, true, SharedSyncOptions{}, nil)

	script := fmt.Sprintf("set -e\n[ -d %s ]\nln -sfn %s %s\n", sshkit.ShellQuote(targetDir), sshkit.ShellQuote(targetDir), sshkit.ShellQuote(currentLink))
	if out, err := runDirScript(client, depDir, script); err != nil {
		return fmt.Errorf("%w (%s)", err, strings.TrimSpace(out))
	}
	if err := e.activateProcess(ctx, client, proj, dep, prevRelease, false, emit); err != nil {
		return err
	}
	if dep.CaddyEnabled {
		if err := caddy.Apply(client, dep, func(msg string) { emit("caddy", "%s", msg) }); err != nil {
			return err
		}
	}
	if err := e.runHealthCheck(ctx, client, dep, emit); err != nil {
		return fmt.Errorf("回滚后的版本健康检查也未通过: %w", err)
	}
	emit("rollback", "已自动回滚到 %s，服务恢复运行", prevRelease)
	return nil
}

// Rollback switches current symlink to a previous release directory on the target host in ~1 second.
func (e *Engine) Rollback(ctx context.Context, deploymentID, targetVersion string, onLog func(stage, msg string)) (*model.Release, error) {
	targetVersion = strings.TrimSpace(targetVersion)
	if targetVersion == "" || targetVersion == "." || targetVersion == ".." || strings.ContainsAny(targetVersion, "/\\") {
		return nil, fmt.Errorf("无效的回滚目标版本: %q", targetVersion)
	}
	unlock, err := e.lockDeployment(deploymentID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	dep, err := e.Store.GetDeployment(deploymentID)
	if err != nil {
		return nil, err
	}
	if model.IsLocalHostID(dep.HostID) && e.LocalGuard != nil {
		if err := e.LocalGuard(); err != nil {
			return nil, err
		}
	}
	proj, _ := e.Store.GetProject(dep.ProjectID)
	host, err := e.Store.GetHost(dep.HostID)
	if err != nil {
		return nil, err
	}
	depDir := dep.EffectiveRemoteDir()

	var logBuf strings.Builder
	emit := func(stage, format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		logBuf.WriteString(fmt.Sprintf("[%s] [%s] %s\n", time.Now().Format("15:04:05"), stage, msg))
		if onLog != nil {
			onLog(stage, msg)
		}
	}

	rel, err := e.Store.CreateRelease(model.Release{
		DeploymentID: dep.ID,
		Version:      targetVersion,
		Action:       "rollback",
		Status:       "running",
	})
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*model.Release, error) {
		emit("error", "回滚失败: %v", err)
		_ = e.Store.FinishRelease(rel.ID, "failed", logBuf.String())
		return rel, err
	}

	if model.IsLocalHostID(dep.HostID) {
		emit("local", "在本机目录 %s 执行版本回滚 -> %s...", depDir, targetVersion)
	} else {
		emit("ssh", "连接目标机 %s 执行版本回滚 -> %s...", host.Name, targetVersion)
	}
	client, err := sshkit.ConnectTarget(ctx, host, 12*time.Second)
	if err != nil {
		return fail(err)
	}
	defer client.Close()

	targetDir := path.Join(depDir, "releases", targetVersion)
	currentLink := path.Join(depDir, "current")
	checkScript := fmt.Sprintf(`set -e
if [ ! -d %s ]; then
  echo "历史版本目录不存在: %s" >&2
  exit 1
fi
`, sshkit.ShellQuote(targetDir), sshkit.ShellQuote(targetDir))
	if out, err := runDirScript(client, depDir, checkScript); err != nil {
		return fail(fmt.Errorf("%w (%s)", err, strings.TrimSpace(out)))
	}

	curManifest := readTargetManifest(client, depDir, path.Join(currentLink, ".manifest.json"))
	targetManifest := readTargetManifest(client, depDir, path.Join(targetDir, ".manifest.json"))
	if err := e.preserveRuntimeFiles(ctx, client, proj, dep, curManifest, targetManifest, targetDir, emit); err != nil {
		return fail(err)
	}
	if err := e.syncSharedPaths(client, proj, dep, targetVersion, true, SharedSyncOptions{}, emit); err != nil {
		return fail(err)
	}

	if out, err := runDirScript(client, depDir, fmt.Sprintf("set -e\nln -sfn %s %s\n", sshkit.ShellQuote(targetDir), sshkit.ShellQuote(currentLink))); err != nil {
		return fail(fmt.Errorf("%w (%s)", err, strings.TrimSpace(out)))
	}

	if err := e.activateProcess(ctx, client, proj, dep, targetVersion, false, emit); err != nil {
		return fail(err)
	}
	if err := e.runHealthCheck(ctx, client, dep, emit); err != nil {
		return fail(err)
	}

	_ = e.Store.UpdateDeploymentRuntime(dep.ID, targetVersion, "running", "已回滚至 "+targetVersion, true)
	emit("done", "回滚成功！当前版本：%s", targetVersion)
	_ = e.Store.FinishRelease(rel.ID, "success", logBuf.String())
	rel.Status = "success"
	rel.LogOutput = logBuf.String()
	return rel, nil
}

// ListRemoteReleases returns the versions still present in target <remote_dir>/releases/.
func (e *Engine) ListRemoteReleases(ctx context.Context, deploymentID string) ([]string, error) {
	dep, err := e.Store.GetDeployment(deploymentID)
	if err != nil {
		return nil, err
	}
	if model.IsLocalHostID(dep.HostID) && e.LocalGuard != nil {
		if err := e.LocalGuard(); err != nil {
			return nil, err
		}
	}
	host, err := e.Store.GetHost(dep.HostID)
	if err != nil {
		return nil, err
	}
	client, err := sshkit.ConnectTarget(ctx, host, 10*time.Second)
	if err != nil {
		return nil, err
	}
	defer client.Close()

	depDir := dep.EffectiveRemoteDir()
	out, err := runDirScript(client, depDir, fmt.Sprintf("ls -1t %s/releases 2>/dev/null || true", sshkit.ShellQuote(depDir)))
	if err != nil {
		return nil, err
	}
	versions := make([]string, 0)
	for _, line := range strings.Split(out, "\n") {
		if v := strings.TrimSpace(line); v != "" {
			versions = append(versions, v)
		}
	}
	return versions, nil
}

func (e *Engine) transferAndExtract(
	ctx context.Context,
	client sshkit.Target,
	dep *model.Deployment,
	proj *model.Project,
	artifact *model.Artifact,
	version string,
	incremental bool,
	emit func(stage, format string, args ...any),
) error {
	if emit == nil {
		emit = func(string, string, ...any) {}
	}
	depDir := dep.EffectiveRemoteDir()
	reused := make([]string, 0)
	changed := make(map[string]bool)
	uploadLocalPath := artifact.FilePath
	effectiveRules := deploystore.EffectiveSharedPaths(proj, dep)

	isInsideSharedPath := func(relPath string) bool {
		clean := strings.TrimPrefix(path.Clean("/"+relPath), "/")
		for _, sr := range effectiveRules {
			if clean == sr.Path || strings.HasPrefix(clean, sr.Path+"/") {
				return true
			}
		}
		return false
	}

	// Read target current/.manifest.json (used both for incremental delta optimization and zero-config runtime file preservation).
	remoteManifest := readTargetManifest(client, depDir, path.Join(depDir, "current", ".manifest.json"))

	if incremental {
		// Manifest values encode "<sha256>:<unix_mtime>:<octal_mode>", so content, mtime, or permission changes trigger re-upload.
		changedNames := make([]string, 0)
		for relPath, fp := range artifact.Manifest {
			if oldFP, ok := remoteManifest[relPath]; ok && oldFP == fp && !isInsideSharedPath(relPath) {
				reused = append(reused, relPath)
			} else {
				changed[relPath] = true
				changedNames = append(changedNames, relPath)
			}
		}
		sort.Strings(reused)
		sort.Strings(changedNames)

		if len(reused) > 0 {
			tmpDeltaPath, err := BuildDeltaTarGz(artifact.FilePath, changed, artifact.Manifest)
			if err == nil {
				defer os.Remove(tmpDeltaPath)
				deltaStat, _ := os.Stat(tmpDeltaPath)
				uploadLocalPath = tmpDeltaPath
				sample := formatFileSample(changedNames, 8)
				if sample != "" {
					emit("transfer", "增量传输命中：复用 %d 个未变更文件，同步 %d 个变更文件（%s / 原包 %s）：%s",
						len(reused), len(changed), formatBytes(deltaStat.Size()), formatBytes(artifact.SizeBytes), sample)
				} else {
					emit("transfer", "增量传输命中：复用 %d 个未变更文件，同步 %d 个变更文件（%s / 原包 %s）",
						len(reused), len(changed), formatBytes(deltaStat.Size()), formatBytes(artifact.SizeBytes))
				}
			} else {
				// Delta packaging failed; clear reused so we extract the full archive cleanly.
				reused = nil
				emit("transfer", "增量打包回退为全量同步：%d 个文件（%s）", len(artifact.Manifest), formatBytes(artifact.SizeBytes))
			}
		} else {
			emit("transfer", "全量同步产物：%d 个文件（%s）%s",
				len(artifact.Manifest), formatBytes(artifact.SizeBytes), formatManifestSampleSuffix(artifact.Manifest, 8))
		}
	} else {
		emit("transfer", "全量同步产物：%d 个文件（%s）%s",
			len(artifact.Manifest), formatBytes(artifact.SizeBytes), formatManifestSampleSuffix(artifact.Manifest, 8))
	}

	releaseDir := path.Join(depDir, "releases", version)
	currentDir := path.Join(depDir, "current")

	// Fast, zero-SSH, zero-sudo local extraction when deploying to a user-writable local directory.
	if client.IsLocal() && sshkit.IsLocalPathUserWritable(depDir) {
		emit("extract", "直接解压到本地版本目录 %s（免 SFTP / 免 sudo）...", releaseDir)
		for _, d := range []string{filepath.Join(depDir, "shared"), filepath.Join(depDir, "releases"), filepath.FromSlash(releaseDir)} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return fmt.Errorf("创建本地部署目录失败: %w", err)
			}
		}
		for _, relPath := range reused {
			clean := filepath.Clean(filepath.FromSlash(relPath))
			if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
				continue
			}
			srcFile := filepath.Join(filepath.FromSlash(currentDir), clean)
			dstFile := filepath.Join(filepath.FromSlash(releaseDir), clean)
			if err := os.MkdirAll(filepath.Dir(dstFile), 0o755); err != nil {
				return err
			}
			if err := os.Link(srcFile, dstFile); err != nil {
				if copyErr := copyFileLocal(srcFile, dstFile); copyErr != nil {
					return fmt.Errorf("复用历史版本文件 %s 失败: %w", relPath, copyErr)
				}
			}
		}
		if err := extractTarGzLocal(uploadLocalPath, filepath.FromSlash(releaseDir)); err != nil {
			return fmt.Errorf("本地解压产物失败: %w", err)
		}
		return e.preserveRuntimeFiles(ctx, client, proj, dep, remoteManifest, artifact.Manifest, releaseDir, emit)
	}

	stageDir := fmt.Sprintf("/tmp/dashbord-stage-%s", uuid.NewString()[:8])
	remotePkg := path.Join(stageDir, "pkg.tar.gz")
	defer func() {
		_, _ = client.Run("rm -rf " + sshkit.ShellQuote(stageDir))
	}()

	lastPct := -1
	err := client.UploadFile(ctx, uploadLocalPath, remotePkg, func(sent, total int64) {
		if total <= 0 {
			return
		}
		pct := int((sent * 100) / total)
		if pct >= lastPct+20 || pct == 100 {
			lastPct = pct
			if !client.IsLocal() {
				emit("transfer", "高速传输部署包: %d%% (%s / %s)", pct, formatBytes(sent), formatBytes(total))
			}
		}
	})
	if err != nil {
		return err
	}

	// Reused (unchanged) files are hard-linked from the current release in one bulk `cp -al`, driven by a
	// NUL-separated list file. Emitting one shell line per file made the script grow with the project size.
	reuseScript := ""
	if len(reused) > 0 {
		listFile, err := os.CreateTemp("", "dashbord-reuse-*.list")
		if err != nil {
			return err
		}
		listPath := listFile.Name()
		defer os.Remove(listPath)
		for _, p := range reused {
			_, _ = listFile.WriteString(p)
			_, _ = listFile.Write([]byte{0})
		}
		if err := listFile.Close(); err != nil {
			return err
		}
		remoteList := path.Join(stageDir, "reuse.list")
		if err := client.UploadFile(ctx, listPath, remoteList, nil); err != nil {
			return fmt.Errorf("上传复用文件清单失败: %w", err)
		}
		qCur, qRel, qList := sshkit.ShellQuote(currentDir), sshkit.ShellQuote(releaseDir), sshkit.ShellQuote(remoteList)
		// Hard links first (GNU cp); if that fails (cross-device, or BSD/macOS cp without --parents),
		// start the fresh release dir over and copy through tar, which both GNU tar and bsdtar support.
		reuseScript = fmt.Sprintf(`if ! (cd %s && xargs -0 -r cp -al --parents -t %s < %s) 2>/dev/null; then
  rm -rf %s && mkdir -p %s
  (cd %s && tar -cf - --null -T %s) | (cd %s && tar -xpf -)
fi
`, qCur, qRel, qList, qRel, qRel, qCur, qList, qRel)
	}

	emit("extract", "使用 sudo 提权解压到 %s...", releaseDir)
	extractScript := fmt.Sprintf(`set -e
mkdir -p %s/shared %s/releases %s
%s
tar -xzf %s -C %s
rm -rf %s
`, sshkit.ShellQuote(depDir), sshkit.ShellQuote(depDir), sshkit.ShellQuote(releaseDir),
		reuseScript, sshkit.ShellQuote(remotePkg), sshkit.ShellQuote(releaseDir), sshkit.ShellQuote(stageDir))

	if out, err := client.RunSudo(extractScript); err != nil {
		return fmt.Errorf("解压部署包失败: %w (%s)", err, strings.TrimSpace(out))
	}
	return e.preserveRuntimeFiles(ctx, client, proj, dep, remoteManifest, artifact.Manifest, releaseDir, emit)
}

func copyFileLocal(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, cpErr := io.Copy(out, in)
	closeErr := out.Close()
	if cpErr != nil {
		return cpErr
	}
	return closeErr
}

func (e *Engine) syncSharedConfigs(client sshkit.Target, proj *model.Project, dep *model.Deployment, relVersion string, hasReleaseDir bool, syncOpts SharedSyncOptions, emit func(stage, format string, args ...any)) error {
	depDir := dep.EffectiveRemoteDir()
	// Merge service-level default env vars with per-instance overrides
	mergedEnv := model.MergeEnvVars(proj.DefaultEnvVars, dep.EnvVars)
	var envBuf strings.Builder
	envBuf.WriteString("# Managed by Dashbord (service defaults + instance overrides)\n")
	for _, kv := range mergedEnv {
		k := strings.TrimSpace(kv.Key)
		if k == "" {
			continue
		}
		val := strings.ReplaceAll(kv.Value, "\r", "")
		val = strings.ReplaceAll(val, "\n", `\n`)
		envBuf.WriteString(fmt.Sprintf("%s=%s\n", k, val))
	}
	envPath := path.Join(depDir, "shared", ".env")
	if len(mergedEnv) > 0 {
		emit("config", "同步环境变量到 shared/.env（共 %d 项，其中服务默认 %d 项 / 实例覆盖 %d 项）",
			len(mergedEnv), len(proj.DefaultEnvVars), len(dep.EnvVars))
	}
	if err := client.WriteRemoteFileSudo(envPath, envBuf.String(), "0600"); err != nil {
		return err
	}

	// For Docker compose mode, symlink shared/.env as .env inside the release dir so compose picks it up automatically
	if dep.ProcessMode == "docker" && dep.DockerConfig.DeployMode == "compose" && hasReleaseDir && relVersion != "" {
		envLink := path.Join(depDir, "releases", relVersion, ".env")
		_, _ = runDirScript(client, depDir, fmt.Sprintf("ln -sfn %s %s", sshkit.ShellQuote(envPath), sshkit.ShellQuote(envLink)))
	}

	// Mount persistent seed_once & protected_config paths into shared/<path> before inline ConfigFiles
	if err := e.syncSharedPaths(client, proj, dep, relVersion, hasReleaseDir, syncOpts, emit); err != nil {
		return err
	}
	effectiveShared := deploystore.EffectiveSharedPaths(proj, dep)

	// Write inline per-instance shared config files and symlink them into the release dir
	for _, cf := range dep.ConfigFiles {
		relPath := strings.TrimPrefix(path.Clean("/"+strings.TrimSpace(cf.Path)), "/")
		if relPath == "" || relPath == "." {
			continue
		}
		sharedFile := path.Join(depDir, "shared", relPath)
		emit("config", "同步单机独立配置文件: shared/%s", relPath)
		if err := client.WriteRemoteFileSudo(sharedFile, cf.Content, "0644"); err != nil {
			return err
		}
		alreadyCoveredBySharedPath := false
		for _, sr := range effectiveShared {
			if relPath == sr.Path || strings.HasPrefix(relPath, sr.Path+"/") {
				alreadyCoveredBySharedPath = true
				break
			}
		}
		if !alreadyCoveredBySharedPath && hasReleaseDir && relVersion != "" && dep.ProcessMode != "legacy" {
			targetLink := path.Join(depDir, "releases", relVersion, relPath)
			linkScript := fmt.Sprintf("set -e\nmkdir -p %s\nln -sfn %s %s\n",
				sshkit.ShellQuote(path.Dir(targetLink)), sshkit.ShellQuote(sharedFile), sshkit.ShellQuote(targetLink))
			if out, err := runDirScript(client, depDir, linkScript); err != nil {
				return fmt.Errorf("软链配置文件失败: %w (%s)", err, strings.TrimSpace(out))
			}
		}
	}
	return nil
}

// BuildDockerRunCmd constructs the `docker run -d ...` shell command for image/dockerfile deployments.
func BuildDockerRunCmd(dep *model.Deployment, imageRef string) string {
	dc := dep.DockerConfig
	cname := dep.EffectiveContainerName()
	restart := strings.TrimSpace(dc.RestartPolicy)
	if restart == "" {
		restart = "unless-stopped"
	}
	depDir := dep.EffectiveRemoteDir()
	envPath := path.Join(depDir, "shared", ".env")

	parts := []string{
		"docker", "run", "-d",
		"--name", sshkit.ShellQuote(cname),
		"--restart", sshkit.ShellQuote(restart),
		"--env-file", sshkit.ShellQuote(envPath),
	}
	if netName := strings.TrimSpace(dc.Network); netName != "" {
		parts = append(parts, "--network", sshkit.ShellQuote(netName))
	}
	for _, p := range dc.Ports {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, "-p", sshkit.ShellQuote(p))
		}
	}
	for _, v := range dc.Volumes {
		if v = strings.TrimSpace(v); v != "" {
			// Resolve relative host volume paths against <remote_dir>/shared so data persists across releases
			if strings.HasPrefix(v, "./") {
				colonIdx := strings.IndexByte(v, ':')
				if colonIdx > 0 {
					hostPart := path.Join(depDir, "shared", strings.TrimPrefix(v[:colonIdx], "./"))
					v = hostPart + v[colonIdx:]
				}
			}
			parts = append(parts, "-v", sshkit.ShellQuote(v))
		}
	}
	if extra := strings.TrimSpace(dc.ExtraArgs); extra != "" {
		parts = append(parts, extra)
	}
	parts = append(parts, sshkit.ShellQuote(imageRef))
	if cmd := strings.TrimSpace(dc.Command); cmd != "" {
		parts = append(parts, cmd)
	}
	return strings.Join(parts, " ")
}

func (e *Engine) activateProcess(ctx context.Context, client sshkit.Target, proj *model.Project, dep *model.Deployment, relVersion string, configSyncOnly bool, emit func(stage, format string, args ...any)) error {
	switch dep.ProcessMode {
	case "process":
		ctrl := e.processCtrl()
		if ctrl == nil {
			return errors.New("本机服务管理组件未启用，无法启动本机托管进程")
		}
		emit("process", "正在通过本机服务托管启动进程: %s...", strings.TrimSpace(dep.ExecStart))
		var ref *model.ProjectRef
		if proj != nil {
			ref = &model.ProjectRef{ID: proj.ID, Name: proj.Name, DefaultEnvVars: proj.DefaultEnvVars}
		}
		svcID, err := ctrl.DeployProcess(ctx, ref, dep)
		if err != nil {
			return err
		}
		emit("process", "本机托管进程已启动并联动「本机服务」(ID: %s)", svcID)
		return nil
	case "systemd":
		return svcmgr.Install(client, dep, func(format string, args ...any) {
			emit(svcmgr.Kind(client.Host()), format, args...)
		})
	case "docker":
		return e.activateDocker(ctx, client, dep, relVersion, configSyncOnly, emit)
	case "legacy":
		if strings.TrimSpace(dep.LegacyStartCmd) != "" {
			emit("legacy", "执行存量服务重启命令...")
			cmd := dep.LegacyStartCmd
			if strings.TrimSpace(dep.LegacyStopCmd) != "" {
				cmd = dep.LegacyStopCmd + "\nsleep 1\n" + dep.LegacyStartCmd
			}
			depDir := dep.EffectiveRemoteDir()
			full := fmt.Sprintf("cd %s 2>/dev/null || true\n%s", sshkit.ShellQuote(depDir), cmd)
			if out, err := runDirScript(client, depDir, full); err != nil {
				return fmt.Errorf("存量重启失败: %w (%s)", err, strings.TrimSpace(out))
			}
		}
	case "static":
		emit("process", "前端静态站点无需启动后台守护进程")
	}
	return nil
}

func (e *Engine) activateDocker(ctx context.Context, client sshkit.Target, dep *model.Deployment, relVersion string, configSyncOnly bool, emit func(stage, format string, args ...any)) error {
	dc := dep.DockerConfig
	cname := dep.EffectiveContainerName()
	deployMode := strings.TrimSpace(dc.DeployMode)
	if deployMode == "" {
		if strings.TrimSpace(dc.ComposeFile) != "" {
			deployMode = "compose"
		} else if strings.TrimSpace(dc.Image) != "" {
			deployMode = "image"
		} else {
			deployMode = "dockerfile"
		}
	}

	// Ensure docker is available on target host
	checkOut, checkErr := runDockerScript(client, "command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1")
	if checkErr != nil {
		if client.IsLocal() {
			return fmt.Errorf("本机未安装或未启动 Docker（请确认 Docker Desktop / OrbStack / dockerd 正在运行）: %s", strings.TrimSpace(checkOut))
		}
		return fmt.Errorf("目标机器未安装或未启动 Docker（请先在「新机初始化脚本」中一键安装 Docker）: %s", strings.TrimSpace(checkOut))
	}

	depDir := dep.EffectiveRemoteDir()
	// Pre-create relative shared volume dirs so bind mounts work cleanly
	var mkdirVols strings.Builder
	for _, v := range dc.Volumes {
		v = strings.TrimSpace(v)
		if strings.HasPrefix(v, "./") {
			if idx := strings.IndexByte(v, ':'); idx > 0 {
				hostPart := path.Join(depDir, "shared", strings.TrimPrefix(v[:idx], "./"))
				mkdirVols.WriteString(fmt.Sprintf("mkdir -p %s\n", sshkit.ShellQuote(hostPart)))
			}
		}
	}
	if mkdirVols.Len() > 0 {
		_, _ = runDirScript(client, depDir, mkdirVols.String())
	}

	switch deployMode {
	case "compose":
		composeFile := strings.TrimSpace(dc.ComposeFile)
		if composeFile == "" {
			composeFile = "docker-compose.yml"
		}
		workDir := path.Join(depDir, "current")
		envPath := path.Join(depDir, "shared", ".env")
		buildFlag := "--build --force-recreate"
		if configSyncOnly {
			buildFlag = "--force-recreate"
		}
		pullFlag := ""
		if dc.PullAlways {
			pullFlag = "--pull always"
		}
		emit("docker", "正在使用 Docker Compose 启动项目 %s (%s)...", cname, composeFile)
		script := fmt.Sprintf(`set -e
cd %s
ln -sfn %s .env
docker compose -p %s -f %s up -d %s %s --remove-orphans
docker compose -p %s -f %s ps
`, sshkit.ShellQuote(workDir), sshkit.ShellQuote(envPath),
			sshkit.ShellQuote(cname), sshkit.ShellQuote(composeFile), buildFlag, pullFlag,
			sshkit.ShellQuote(cname), sshkit.ShellQuote(composeFile))
		if _, err := runDockerStream(ctx, client, script, func(line string) { emit("docker", "%s", line) }); err != nil {
			return fmt.Errorf("Docker Compose 启动失败: %w", err)
		}
		emit("docker", "Docker Compose 项目 %s 已启动", cname)
		return nil

	case "image":
		img := strings.TrimSpace(dc.Image)
		if img == "" {
			return fmt.Errorf("Docker 镜像模式必须填写镜像地址 (例如 nginx:alpine)")
		}
		if dc.PullAlways {
			emit("docker", "拉取最新镜像 %s...", img)
			if _, err := runDockerStream(ctx, client, "docker pull "+sshkit.ShellQuote(img), func(line string) { emit("docker", "%s", line) }); err != nil {
				return fmt.Errorf("拉取 Docker 镜像失败: %w", err)
			}
		}
		runCmd := BuildDockerRunCmd(dep, img)
		emit("docker", "重建并启动容器 %s (镜像: %s)...", cname, img)
		script := fmt.Sprintf("set -e\ndocker rm -f %s >/dev/null 2>&1 || true\n%s\n", sshkit.ShellQuote(cname), runCmd)
		if _, err := runDockerStream(ctx, client, script, func(line string) { emit("docker", "%s", line) }); err != nil {
			return fmt.Errorf("启动 Docker 容器失败: %w", err)
		}
		emit("docker", "Docker 容器 %s 已运行", cname)
		return nil

	default: // dockerfile
		dockerfile := strings.TrimSpace(dc.Dockerfile)
		if dockerfile == "" {
			dockerfile = "Dockerfile"
		}
		tagVer := relVersion
		if tagVer == "" {
			tagVer = "latest"
		}
		baseRepo := strings.TrimSpace(dc.Image)
		if baseRepo == "" {
			baseRepo = cname
		}
		// Strip existing tag if user included one
		if colon := strings.LastIndex(baseRepo, ":"); colon > strings.LastIndex(baseRepo, "/") {
			baseRepo = baseRepo[:colon]
		}
		imageTag := fmt.Sprintf("%s:%s", baseRepo, tagVer)
		latestTag := fmt.Sprintf("%s:latest", baseRepo)
		workDir := path.Join(depDir, "current")

		if !configSyncOnly {
			// Check if image for this version already exists (e.g. fast rollback!)
			_, imgExists := runDockerScript(client, "docker image inspect "+sshkit.ShellQuote(imageTag)+" >/dev/null 2>&1")
			if imgExists != nil {
				var buildArgFlags strings.Builder
				for _, ba := range dc.BuildArgs {
					if k := strings.TrimSpace(ba.Key); k != "" {
						buildArgFlags.WriteString(fmt.Sprintf(" --build-arg %s", sshkit.ShellQuote(k+"="+ba.Value)))
					}
				}
				pullOpt := ""
				if dc.PullAlways {
					pullOpt = " --pull"
				}
				emit("docker", "正在构建 Docker 镜像 %s (Dockerfile: %s)...", imageTag, dockerfile)
				buildScript := fmt.Sprintf("set -e\ncd %s\ndocker build%s%s -f %s -t %s -t %s .\n",
					sshkit.ShellQuote(workDir), pullOpt, buildArgFlags.String(),
					sshkit.ShellQuote(dockerfile), sshkit.ShellQuote(imageTag), sshkit.ShellQuote(latestTag))
				if _, err := runDockerStream(ctx, client, buildScript, func(line string) { emit("docker", "%s", line) }); err != nil {
					return fmt.Errorf("Docker 镜像构建失败: %w", err)
				}
			} else {
				emit("docker", "复用已有镜像版本 %s（秒级切换）", imageTag)
			}
		} else {
			// config_sync: reuse current version tag or latest
			if _, err := runDockerScript(client, "docker image inspect "+sshkit.ShellQuote(imageTag)+" >/dev/null 2>&1"); err != nil {
				imageTag = latestTag
			}
		}

		runCmd := BuildDockerRunCmd(dep, imageTag)
		emit("docker", "重建并启动容器 %s (镜像: %s)...", cname, imageTag)
		script := fmt.Sprintf("set -e\ndocker rm -f %s >/dev/null 2>&1 || true\n%s\n", sshkit.ShellQuote(cname), runCmd)
		if _, err := runDockerStream(ctx, client, script, func(line string) { emit("docker", "%s", line) }); err != nil {
			return fmt.Errorf("启动 Docker 容器失败: %w", err)
		}
		emit("docker", "Docker 容器 %s 已启动", cname)
		return nil
	}
}

func parseTCPTarget(raw string) (host string, port int, err error) {
	hostPort := strings.TrimSpace(raw)
	h := "127.0.0.1"
	p := hostPort
	if idx := strings.LastIndex(hostPort, ":"); idx >= 0 {
		if idx > 0 {
			h = hostPort[:idx]
		}
		p = hostPort[idx+1:]
	}
	h = strings.Trim(h, "[]")
	portNum, convErr := strconv.Atoi(strings.TrimSpace(p))
	if convErr != nil || portNum < 1 || portNum > 65535 || !isSafeHostToken(h) {
		return "", 0, fmt.Errorf("无效的 TCP 健康检查目标 %q（示例：127.0.0.1:8080）", raw)
	}
	return h, portNum, nil
}

func (e *Engine) runHealthCheck(ctx context.Context, client sshkit.Target, dep *model.Deployment, emit func(stage, format string, args ...any)) error {
	if dep.HealthCheckType == "" || dep.HealthCheckType == "none" || strings.TrimSpace(dep.HealthCheckTarget) == "" {
		return nil
	}
	timeout := dep.HealthCheckTimeout
	if timeout <= 0 {
		timeout = 15
	}
	emit("health", "执行部署后健康检查 (%s -> %s，超时 %ds)...", dep.HealthCheckType, dep.HealthCheckTarget, timeout)

	var tcpHost string
	var tcpPort int
	if dep.HealthCheckType == "tcp" {
		var err error
		tcpHost, tcpPort, err = parseTCPTarget(dep.HealthCheckTarget)
		if err != nil {
			return err
		}
	}

	deadline := time.Now().Add(time.Duration(timeout) * time.Second)
	var lastErr string
	for time.Now().Before(deadline) {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if client.IsLocal() {
			switch dep.HealthCheckType {
			case "http":
				targetURL := strings.TrimSpace(dep.HealthCheckTarget)
				hc := &http.Client{Timeout: 3 * time.Second}
				req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
				if reqErr != nil {
					return fmt.Errorf("无效的 HTTP 健康检查地址 %q: %w", targetURL, reqErr)
				}
				resp, doErr := hc.Do(req)
				if doErr == nil {
					_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
					_ = resp.Body.Close()
					if resp.StatusCode >= 200 && resp.StatusCode < 400 {
						emit("health", "健康检查通过！(HTTP %d)", resp.StatusCode)
						return nil
					}
					lastErr = fmt.Sprintf("HTTP %d", resp.StatusCode)
				} else {
					lastErr = doErr.Error()
				}
			case "tcp":
				addr := net.JoinHostPort(tcpHost, strconv.Itoa(tcpPort))
				conn, dialErr := net.DialTimeout("tcp", addr, 2*time.Second)
				if dialErr == nil {
					_ = conn.Close()
					emit("health", "健康检查通过！")
					return nil
				}
				lastErr = dialErr.Error()
			default:
				return nil
			}
		} else {
			var checkCmd string
			switch dep.HealthCheckType {
			case "http":
				checkCmd = fmt.Sprintf("curl -fsS --max-time 3 %s >/dev/null", sshkit.ShellQuote(dep.HealthCheckTarget))
			case "tcp":
				devTCP := fmt.Sprintf("/dev/tcp/%s/%d", tcpHost, tcpPort)
				checkCmd = fmt.Sprintf("bash -c %s 2>/dev/null", sshkit.ShellQuote("exec 3<>"+devTCP))
			default:
				return nil
			}
			out, err := client.Run(checkCmd)
			if err == nil {
				emit("health", "健康检查通过！")
				return nil
			}
			lastErr = strings.TrimSpace(out)
			if lastErr == "" {
				lastErr = err.Error()
			}
		}
		time.Sleep(800 * time.Millisecond)
	}
	return fmt.Errorf("健康检查在 %ds 内未通过 (%s): %s", timeout, dep.HealthCheckTarget, lastErr)
}

func isSafeHostToken(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == ':' || c == '_' {
			continue
		}
		return false
	}
	return true
}

type CleanupOptions struct {
	CleanupService bool `json:"cleanup_service"`
	CleanupCaddy   bool `json:"cleanup_caddy"`
	CleanupFiles   bool `json:"cleanup_files"`
}

// CleanupRemoteResources stops/removes supervised processes, systemd units, Docker containers/compose stacks,
// Caddy snippets, and optionally the target app directory when unbinding a deployment.
func (e *Engine) CleanupRemoteResources(ctx context.Context, dep *model.Deployment, opts CleanupOptions) ([]string, error) {
	if !opts.CleanupService && !opts.CleanupCaddy && !opts.CleanupFiles {
		return nil, nil
	}
	if model.IsLocalHostID(dep.HostID) && e.LocalGuard != nil {
		if err := e.LocalGuard(); err != nil {
			return nil, err
		}
	}
	host, err := e.Store.GetHost(dep.HostID)
	if err != nil {
		return nil, err
	}
	client, err := sshkit.ConnectTarget(ctx, host, 12*time.Second)
	if err != nil {
		return nil, fmt.Errorf("连接机器 %s 清理资源失败: %w", host.Name, err)
	}
	defer client.Close()

	depDir := dep.EffectiveRemoteDir()
	var logs []string
	if opts.CleanupService {
		switch dep.ProcessMode {
		case "process":
			if ctrl := e.processCtrl(); ctrl != nil {
				if err := ctrl.RemoveProcess(ctx, dep); err != nil {
					return logs, err
				}
				logs = append(logs, "已停止并移除本机托管服务")
			}
		case "systemd":
			if dep.ServiceName != "" {
				if err := svcmgr.Remove(client, dep); err != nil {
					return logs, err
				}
				logs = append(logs, "已停止并卸载 "+svcmgr.Kind(host)+" 服务: "+dep.ServiceName)
			}
		case "docker":
			cname := dep.EffectiveContainerName()
			if dep.DockerConfig.DeployMode == "compose" {
				composeFile := strings.TrimSpace(dep.DockerConfig.ComposeFile)
				if composeFile == "" {
					composeFile = "docker-compose.yml"
				}
				workDir := path.Join(depDir, "current")
				script := fmt.Sprintf("cd %s 2>/dev/null && docker compose -p %s -f %s down --remove-orphans || docker compose -p %s down --remove-orphans 2>/dev/null || true",
					sshkit.ShellQuote(workDir), sshkit.ShellQuote(cname), sshkit.ShellQuote(composeFile), sshkit.ShellQuote(cname))
				_, _ = runDockerScript(client, script)
				logs = append(logs, "已停止并清理 Docker Compose 项目: "+cname)
			} else {
				_, _ = runDockerScript(client, "docker rm -f "+sshkit.ShellQuote(cname)+" >/dev/null 2>&1 || true")
				logs = append(logs, "已停止并移除 Docker 容器: "+cname)
			}
		case "legacy":
			if strings.TrimSpace(dep.LegacyStopCmd) != "" {
				full := fmt.Sprintf("cd %s 2>/dev/null || true\n%s || true", sshkit.ShellQuote(depDir), dep.LegacyStopCmd)
				_, _ = runDirScript(client, depDir, full)
				logs = append(logs, "已执行存量服务停止命令")
			}
		}
	}

	if opts.CleanupCaddy && dep.CaddyEnabled {
		if err := caddy.Remove(client, dep.CaddyKey()); err != nil {
			return logs, err
		}
		logs = append(logs, "已移除 Caddy 站点配置并重载: "+dep.CaddyKey()+".caddy")
	}

	if opts.CleanupFiles {
		cleanDir := path.Clean(strings.TrimSpace(depDir))
		// Strict safety guard: only allow deleting paths at least 3 segments deep (e.g. /opt/dashbord/apps/foo or /Users/alice/.dashbord/apps/foo)
		segs := strings.Split(strings.Trim(cleanDir, "/"), "/")
		if !strings.HasPrefix(cleanDir, "/") || len(segs) < 3 {
			return logs, fmt.Errorf("出于安全保护，拒绝自动删除浅层目录 %q", cleanDir)
		}
		if out, err := runDirScript(client, cleanDir, "rm -rf "+sshkit.ShellQuote(cleanDir)); err != nil {
			return logs, fmt.Errorf("清理部署目录失败: %w (%s)", err, strings.TrimSpace(out))
		}
		logs = append(logs, "已清理部署目录: "+cleanDir)
	}

	return logs, nil
}

// ---------- Packaging & Delta Tarball Helpers ----------

type packedFileEntry struct {
	absPath   string
	relDest   string
	info      os.FileInfo
	forceExec bool
}

func PackMappingsToTarGz(workDir string, mappings []model.ArtifactMapping, ignores []string, outPath string) (map[string]string, int, error) {
	manifest, count, _, err := packMappingsToTarGz(workDir, mappings, ignores, outPath)
	return manifest, count, err
}

func packMappingsToTarGz(workDir string, mappings []model.ArtifactMapping, ignores []string, outPath string) (map[string]string, int, int, error) {
	entries := make([]packedFileEntry, 0)
	indexByDest := make(map[string]int)
	ignoredCount := 0

	addOrReplace := func(entry packedFileEntry) {
		entry.relDest = strings.TrimPrefix(path.Clean("/"+entry.relDest), "/")
		if entry.relDest == "" || entry.relDest == "." {
			return
		}
		if idx, exists := indexByDest[entry.relDest]; exists {
			entries[idx] = entry
			return
		}
		indexByDest[entry.relDest] = len(entries)
		entries = append(entries, entry)
	}

	for _, m := range mappings {
		src := expandHome(strings.TrimSpace(m.Source))
		if src == "" {
			continue
		}
		if !filepath.IsAbs(src) && workDir != "" {
			src = filepath.Join(workDir, src)
		}
		info, err := os.Stat(src)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("映射源路径不存在 %s: %w", src, err)
		}

		targetBase := strings.Trim(filepath.ToSlash(strings.TrimSpace(m.Target)), "/")
		if targetBase == "." {
			targetBase = ""
		}

		if !info.IsDir() {
			relTarget := targetBase
			if relTarget == "" {
				relTarget = filepath.Base(src)
			}
			if shouldIgnore(relTarget, path.Base(relTarget), false, ignores) {
				ignoredCount++
				continue
			}
			addOrReplace(packedFileEntry{
				absPath:   src,
				relDest:   relTarget,
				info:      info,
				forceExec: m.Executable,
			})
			continue
		}

		if targetBase != "" && shouldIgnore(targetBase, path.Base(targetBase), true, ignores) {
			ignoredCount++
			continue
		}

		// Follow a root symlink so filepath.WalkDir actually traverses symlinked project/build dirs.
		walkRoot := src
		if resolved, rErr := filepath.EvalSymlinks(src); rErr == nil {
			walkRoot = resolved
		}

		err = filepath.WalkDir(walkRoot, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			rel, err := filepath.Rel(walkRoot, p)
			if err != nil {
				return err
			}
			if rel == "." {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			destPath := relSlash
			if targetBase != "" {
				destPath = path.Join(targetBase, relSlash)
			}
			if shouldIgnore(rel, d.Name(), d.IsDir(), ignores) || (targetBase != "" && shouldIgnore(destPath, d.Name(), d.IsDir(), ignores)) {
				ignoredCount++
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			finfo, err := d.Info()
			if err != nil {
				return err
			}
			if finfo.Mode()&os.ModeSymlink != 0 {
				targetInfo, sErr := os.Stat(p)
				if sErr != nil || !targetInfo.Mode().IsRegular() {
					return nil
				}
				finfo = targetInfo
			} else if !finfo.Mode().IsRegular() {
				return nil
			}
			addOrReplace(packedFileEntry{
				absPath:   p,
				relDest:   destPath,
				info:      finfo,
				forceExec: m.Executable,
			})
			return nil
		})
		if err != nil {
			return nil, 0, 0, err
		}
	}

	outFile, err := os.Create(outPath)
	if err != nil {
		return nil, 0, 0, err
	}
	defer outFile.Close()

	gz, _ := gzip.NewWriterLevel(outFile, gzip.BestSpeed)
	defer gz.Close()
	tw := tar.NewWriter(gz)
	defer tw.Close()

	manifest := make(map[string]string, len(entries))
	for _, entry := range entries {
		if err := writeFileToTar(tw, entry.absPath, entry.relDest, entry.info, entry.forceExec, manifest); err != nil {
			return nil, 0, 0, err
		}
	}

	// Embed .manifest.json inside the archive for future incremental deployments
	manifestBytes, _ := json.MarshalIndent(manifest, "", "  ")
	if err := tw.WriteHeader(&tar.Header{
		Name:    ".manifest.json",
		Size:    int64(len(manifestBytes)),
		Mode:    0o644,
		ModTime: time.Now(),
	}); err != nil {
		return nil, 0, 0, err
	}
	if _, err := tw.Write(manifestBytes); err != nil {
		return nil, 0, 0, err
	}

	return manifest, len(manifest), ignoredCount, nil
}

// BuildDeltaTarGz extracts only changed files + .manifest.json from a full archive into a tiny delta archive.
func BuildDeltaTarGz(fullTarGzPath string, changed map[string]bool, manifest map[string]string) (string, error) {
	inFile, err := os.Open(fullTarGzPath)
	if err != nil {
		return "", err
	}
	defer inFile.Close()
	gr, err := gzip.NewReader(inFile)
	if err != nil {
		return "", err
	}
	defer gr.Close()
	tr := tar.NewReader(gr)

	tmpFile, err := os.CreateTemp("", "dashbord-delta-*.tar.gz")
	if err != nil {
		return "", err
	}
	tmpPath := tmpFile.Name()
	gw, _ := gzip.NewWriterLevel(tmpFile, gzip.BestSpeed)
	tw := tar.NewWriter(gw)

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			_ = tw.Close()
			_ = gw.Close()
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
			return "", err
		}
		cleanName := strings.TrimPrefix(path.Clean("/"+hdr.Name), "/")
		if cleanName == ".manifest.json" || changed[cleanName] {
			newHdr := *hdr
			newHdr.Name = cleanName
			if err := tw.WriteHeader(&newHdr); err != nil {
				_ = tw.Close()
				_ = gw.Close()
				_ = tmpFile.Close()
				_ = os.Remove(tmpPath)
				return "", err
			}
			if _, err := io.Copy(tw, tr); err != nil {
				_ = tw.Close()
				_ = gw.Close()
				_ = tmpFile.Close()
				_ = os.Remove(tmpPath)
				return "", err
			}
		}
	}

	if err := tw.Close(); err != nil {
		return "", err
	}
	if err := gw.Close(); err != nil {
		return "", err
	}
	if err := tmpFile.Close(); err != nil {
		return "", err
	}
	return tmpPath, nil
}

func writeFileToTar(tw *tar.Writer, absPath, relDest string, info os.FileInfo, forceExec bool, manifest map[string]string) error {
	relDest = strings.TrimPrefix(path.Clean("/"+relDest), "/")
	data, err := os.ReadFile(absPath)
	if err != nil {
		return err
	}
	mode := int64(info.Mode().Perm())
	if forceExec {
		mode |= 0o755
	}
	sum := sha256.Sum256(data)
	// Include content SHA-256, modification time (Unix seconds), and permission bits so incremental
	// comparisons detect content edits, timestamp updates, and executable-bit changes.
	manifest[relDest] = fmt.Sprintf("%s:%d:%04o", hex.EncodeToString(sum[:]), info.ModTime().Unix(), mode&0o777)

	hdr := &tar.Header{
		Name:    relDest,
		Size:    int64(len(data)),
		Mode:    mode,
		ModTime: info.ModTime(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = tw.Write(data)
	return err
}

func formatFileSample(files []string, limit int) string {
	if len(files) == 0 {
		return ""
	}
	if len(files) <= limit {
		return strings.Join(files, ", ")
	}
	return fmt.Sprintf("%s 等 %d 个文件", strings.Join(files[:limit], ", "), len(files))
}

func formatManifestSampleSuffix(manifest map[string]string, limit int) string {
	if len(manifest) == 0 {
		return ""
	}
	keys := make([]string, 0, len(manifest))
	for k := range manifest {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return "（" + formatFileSample(keys, limit) + "）"
}

func shouldIgnore(relPath, baseName string, isDir bool, patterns []string) bool {
	relSlash := strings.TrimPrefix(filepath.ToSlash(relPath), "./")
	for _, rawPat := range patterns {
		pat := strings.TrimSpace(rawPat)
		if pat == "" {
			continue
		}
		pat = strings.ReplaceAll(pat, "\\", "/")
		dirOnly := strings.HasSuffix(pat, "/")
		for strings.HasPrefix(pat, "./") {
			pat = strings.TrimPrefix(pat, "./")
		}
		pat = strings.TrimPrefix(pat, "/")
		for strings.HasSuffix(pat, "/**") || strings.HasSuffix(pat, "/*") || strings.HasSuffix(pat, "/") {
			if strings.HasSuffix(pat, "/**") {
				pat = strings.TrimSuffix(pat, "/**")
				dirOnly = false
			} else if strings.HasSuffix(pat, "/*") {
				pat = strings.TrimSuffix(pat, "/*")
				dirOnly = false
			} else {
				pat = strings.TrimSuffix(pat, "/")
			}
		}
		if pat == "" {
			continue
		}

		// Descendant of an ignored directory (e.g. pat="logs" or "data/logs" matches "data/logs/a.log")
		if strings.HasPrefix(relSlash, pat+"/") {
			return true
		}

		if strings.Contains(pat, "/") {
			if relSlash == pat {
				if !dirOnly || isDir {
					return true
				}
				continue
			}
			if matchSlashGlob(pat, relSlash) {
				if !dirOnly || isDir {
					return true
				}
			}
			continue
		}

		// Single-segment rule (e.g. "logs", "*.log", ".git")
		if baseName == pat {
			if !dirOnly || isDir {
				return true
			}
			continue
		}
		if ok, _ := path.Match(pat, baseName); ok {
			if !dirOnly || isDir {
				return true
			}
		}
		// Match any ancestor directory segment as defense-in-depth
		if idx := strings.LastIndex(relSlash, "/"); idx > 0 {
			for _, seg := range strings.Split(relSlash[:idx], "/") {
				if seg == pat {
					return true
				}
				if ok, _ := path.Match(pat, seg); ok {
					return true
				}
			}
		}
	}
	return false
}

// matchSlashGlob matches slash-separated patterns supporting single-segment wildcards (*, ?) and ** across segments.
func matchSlashGlob(pat, target string) bool {
	if !strings.Contains(pat, "**") {
		ok, _ := path.Match(pat, target)
		return ok
	}
	patSegs := strings.Split(pat, "/")
	tgtSegs := strings.Split(target, "/")
	var match func(pi, ti int) bool
	match = func(pi, ti int) bool {
		for pi < len(patSegs) && ti < len(tgtSegs) {
			if patSegs[pi] == "**" {
				for pi+1 < len(patSegs) && patSegs[pi+1] == "**" {
					pi++
				}
				if pi == len(patSegs)-1 {
					return true
				}
				for k := ti; k <= len(tgtSegs); k++ {
					if match(pi+1, k) {
						return true
					}
				}
				return false
			}
			ok, _ := path.Match(patSegs[pi], tgtSegs[ti])
			if !ok {
				return false
			}
			pi++
			ti++
		}
		for pi < len(patSegs) && patSegs[pi] == "**" {
			pi++
		}
		return pi == len(patSegs) && ti == len(tgtSegs)
	}
	return match(0, 0)
}

func extractTarGzLocal(srcPath, destDir string) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		clean := filepath.Clean(hdr.Name)
		if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			continue
		}
		target := filepath.Join(destDir, clean)
		switch hdr.Typeflag {
		case tar.TypeDir:
			_ = os.MkdirAll(target, 0o755)
		case tar.TypeReg:
			_ = os.MkdirAll(filepath.Dir(target), 0o755)
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(hdr.Mode))
			if err != nil {
				return err
			}
			_, err = io.Copy(out, tr)
			_ = out.Close()
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func extractZipLocal(srcPath, destDir string) error {
	zr, err := zip.OpenReader(srcPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, zf := range zr.File {
		clean := filepath.Clean(zf.Name)
		if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			continue
		}
		target := filepath.Join(destDir, clean)
		if zf.FileInfo().IsDir() {
			_ = os.MkdirAll(target, 0o755)
			continue
		}
		_ = os.MkdirAll(filepath.Dir(target), 0o755)
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, zf.Mode())
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, err = io.Copy(out, rc)
		_ = rc.Close()
		_ = out.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func detectGitCommit(dir string) string {
	if dir == "" {
		return ""
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return ""
	}
	cmd := exec.Command("git", "log", "-1", "--pretty=format:%h %s")
	cmd.Dir = dir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	if err := cmd.Run(); err != nil {
		return ""
	}
	return strings.TrimSpace(buf.String())
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}
