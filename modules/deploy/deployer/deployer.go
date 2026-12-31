// 发布与回滚执行器按实例互斥，并在解析目标到交付回执期间排除同步恢复。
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
	"maps"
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

	"dashbord/modules/deploy/caddy"
	"dashbord/modules/deploy/domain/delivery"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/monitor"
	"dashbord/modules/deploy/records"
	deploystore "dashbord/modules/deploy/store"
	"dashbord/modules/deploy/svcmgr"
	"dashbord/modules/deploy/targetguard"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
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
	// ProcessCtrl 仅由当前宿主提供，未注册时禁止控制或移除受托进程。
	ProcessCtrl monitor.LocalProcessController
	// ApplyCaddy 为可选的代理适配器，默认使用宿主提供的 Caddy 工具。错误必须进入恢复流程。
	ApplyCaddy func(sshkit.Target, *deploymodel.Deployment, func(string)) error

	busyMu sync.Mutex
	busy   map[string]bool // deployment IDs with a deploy/rollback in progress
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

// DeployOptions 描述单台执行参数。批次准备的文件只能由本机调度器传入，与持久化配置隔离。
type DeployOptions struct {
	// 同批共用的只读副本由调度器统一释放。禁止客户端指定暂存路径或自行开启复用。
	Wave *WaveTransfers `json:"-"`
	// ExpectedUpdatedAt 仅由本机任务入口传给执行器，阻止排队结束后把旧操作应用到新配置。
	ExpectedUpdatedAt time.Time `json:"-"`
	ArtifactID        string    `json:"artifact_id"`        // Deploy from existing local archived artifact
	BuildNow          bool      `json:"build_now"`          // Run local build/pack + archive before deploying
	SkipBuild         bool      `json:"skip_build"`         // Skip running project.BuildCommand and directly sync local files/folders
	Incremental       bool      `json:"incremental"`        // Incremental delta upload
	OverridePath      string    `json:"override_path"`      // Optional ad-hoc local folder or file to deploy directly without manual compression
	OverrideConfigs   []string  `json:"override_configs"`   // Protected config paths explicitly selected to overwrite remote (auto .bak)
	FillMissingPaths  []string  `json:"fill_missing_paths"` // Seed-once paths whose missing files should be replenished from local
	ReinitPaths       []string  `json:"reinit_paths"`       // Seed-once paths explicitly confirmed for .bak backup + re-initialization
	Notes             string    `json:"notes"`
	Action            string    `json:"action"` // deploy | config_sync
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
func (e *Engine) BuildAndArchive(ctx context.Context, project *records.Project, targetArch, notes string, onLog func(stage, msg string)) (*deploymodel.Artifact, error) {
	return e.BuildAndArchiveWithOptions(ctx, project, BuildOptions{
		TargetArch: targetArch,
		Notes:      notes,
	}, onLog)
}

// BuildAndArchiveWithOptions 接收 ctx（取消上下文）、project（本机项目投影）、opts（目标和打包参数）、onLog（可空进度回调）。
// 返回带内容与配置摘要的本机归档。构建、提交漂移、打包或写入失败时不发布，不能用另一个归档代替。
func (e *Engine) BuildAndArchiveWithOptions(ctx context.Context, project *records.Project, opts BuildOptions, onLog func(stage, msg string)) (*deploymodel.Artifact, error) {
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

	// 只为本项目工作目录记录提交。临时导入路径可能来自另一个仓库，不能借用项目的提交号。
	gitCommit := ""
	// 预览、受理、构建之间可能跨越队列等待期。执行命令前最后核对一次，发生变化须重新确认。
	if approved, ok := ctx.Value(reviewedSourceKey{}).(ReviewedSource); ok {
		current, err := ReviewBuildSource(ctx, project.LocalDir, opts.OverridePath)
		if err != nil || !approved.Build || !approved.Matches(current) {
			return nil, delivery.ErrReviewRequired
		}
		gitCommit = current.Commit
	} else if !workDirIsFile && overridePath == "" {
		gitCommit = detectGitCommit(workDir)
	}
	// 命令运行后还会重新核对提交，避免等待构建时工作区切换造成错误溯源。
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

	var mappings []deploymodel.ArtifactMapping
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
		mappings = []deploymodel.ArtifactMapping{{Source: overridePath, Target: target, Executable: execFlag}}
		packWorkDir = ""
	} else if workDirIsFile {
		base := filepath.Base(workDir)
		defaultExec := project.ServiceType == "binary" || (workDirInfo != nil && workDirInfo.Mode().Perm()&0o111 != 0)
		if len(project.ArtifactMappings) == 0 {
			mappings = []deploymodel.ArtifactMapping{{Source: workDir, Target: base, Executable: defaultExec}}
			packWorkDir = ""
		} else {
			mappings = make([]deploymodel.ArtifactMapping, 0, len(project.ArtifactMappings))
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
			mappings = []deploymodel.ArtifactMapping{{Source: ".", Target: "."}}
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
		// 打包器自行清理本次创建的半成品。若同名文件已存在，不能删除另一份成功归档。
		return nil, fmt.Errorf("收集本机文件失败: %w", err)
	}

	stat, err := os.Stat(archivePath)
	if err != nil {
		return nil, err
	}
	archiveHash, err := fileSHA256(archivePath)
	if err != nil {
		_ = os.Remove(archivePath)
		return nil, fmt.Errorf("封存产物摘要失败: %w", err)
	}
	// 构建命令可能替换整个工作目录，直接导入文件也可能在压缩时改变。来源失效时丢弃尚未登记的临时包。
	if approved, ok := ctx.Value(reviewedSourceKey{}).(ReviewedSource); ok {
		current, readErr := ReviewBuildSource(ctx, project.LocalDir, opts.OverridePath)
		// 默认单文件映射的目标名固定，额外比对实际写入压缩包的字节，防止读文件时被短暂替换又恢复。
		directFile := approved.SHA256 != "" && (overridePath != "" || len(project.ArtifactMappings) == 0)
		if readErr != nil || !approved.Matches(current) ||
			directFile && !strings.HasPrefix(manifest[mappings[0].Target], approved.SHA256+":") {
			_ = os.Remove(archivePath)
			return nil, delivery.ErrReviewRequired
		}
	} else if !workDirIsFile && overridePath == "" && gitCommit != detectGitCommit(workDir) {
		_ = os.Remove(archivePath)
		return nil, errors.New("构建期间工作目录的提交已变化，请重新核对后打包")
	}

	arch := model.JoinPlatform(targetOS, targetArch)
	if project.ServiceType == "frontend" || project.ServiceType == "script" || project.ServiceType == "docker" {
		arch = "any"
	}
	notes := opts.Notes
	if notes == "" && overridePath != "" {
		notes = "直接导入本机路径: " + overridePath
	}

	artifact, err := e.archive(project, deploymodel.Artifact{
		ID:          artID,
		ProjectID:   project.ID,
		Version:     version,
		Arch:        arch,
		SourceType:  "build",
		FilePath:    archivePath,
		SizeBytes:   stat.Size(),
		SHA256:      archiveHash,
		Manifest:    manifest,
		GitCommit:   gitCommit,
		BuildDigest: buildConfigDigest(project, opts, model.JoinPlatform(targetOS, targetArch), mappings, allIgnores),
		Notes:       notes,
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

// SaveUploadedArtifact 接收 project（目标项目）、filename（文件名）、r（上传流）、arch、notes（目标和备注）。
// 返回本机重新封装的归档。解包、封存或登记失败均报告错误，不推断提交或构建配置。
func (e *Engine) SaveUploadedArtifact(project *records.Project, filename string, r io.Reader, arch, notes string) (*deploymodel.Artifact, error) {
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
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("写入上传文件失败: %w", err)
	}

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

	manifest, _, err := PackMappingsToTarGz(extractDir, []deploymodel.ArtifactMapping{{Source: ".", Target: "."}}, nil, archivePath)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(archivePath)
	if err != nil {
		return nil, err
	}
	sha, err := fileSHA256(archivePath)
	if err != nil {
		_ = os.Remove(archivePath)
		return nil, fmt.Errorf("封存上传包摘要失败: %w", err)
	}
	if arch == "" {
		arch = "any"
	}
	if notes == "" {
		notes = "手动上传: " + filename
	}

	return e.archive(project, deploymodel.Artifact{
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

// checkActivation 接收 ctx（请求上下文）和 dep（部署记录），在构建、切换或写配置前检查本机权限及服务关联。
// 非本机目标不需要本机执行权。缺失、禁用或关联失效返回错误，保留正在运行的版本。
func (e *Engine) checkActivation(ctx context.Context, dep *deploymodel.Deployment) error {
	if model.IsLocalHostID(dep.HostID) && e.LocalGuard != nil {
		if err := e.LocalGuard(); err != nil {
			return err
		}
	}
	if dep.ProcessMode != "process" {
		return nil
	}
	if e.ProcessCtrl == nil {
		return errors.New("本机服务管理组件未启用")
	}
	return e.ProcessCtrl.CheckProcess(ctx, dep)
}

// Deploy 用 ctx（context.Context）、deploymentID（实例标识）、opts（DeployOptions）执行一次交付。
// onLog（可选阶段日志回调）仅在终态持久化后收到 done。返回发布流水及准备、执行、恢复或记录错误。
// 同一执行器按实例串行，选包后先固化实际身份。数据库事务不跨越远端调用。
func (e *Engine) Deploy(ctx context.Context, deploymentID string, opts DeployOptions, onLog func(stage, msg string)) (result *deploymodel.Release, resultErr error) {
	unlock, err := e.lockDeployment(deploymentID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	// 从读取目标前保护到发布终态和出站登记结束。只保护最后一次写入会让实际远端动作失去本机回执。
	finishOperation, err := e.Store.BeginDeploymentOperation()
	if err != nil {
		return nil, err
	}
	defer finishOperation()
	dep, err := e.Store.GetDeployment(deploymentID)
	if err != nil {
		return nil, err
	}
	if !opts.ExpectedUpdatedAt.IsZero() && !dep.UpdatedAt.Equal(opts.ExpectedUpdatedAt) {
		return nil, delivery.ErrTargetChanged
	}
	if err := e.checkActivation(ctx, dep); err != nil {
		return nil, err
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
	// 已取得实例锁并重读主机和项目，确认后如发生环境改名或执行目标改变，不能进入远端操作。
	if err := checkConfirmation(ctx, dep, proj, host); err != nil {
		return nil, err
	}
	depDir := dep.EffectiveRemoteDir()

	action := opts.Action
	if action == "" {
		action = "deploy"
	}
	if action != "deploy" && action != "config_sync" {
		return nil, errors.New("未知的部署操作")
	}

	// 在锁内按预览时的规则重新核对，避免探测、构建或目标写入先于路径冲突检查。
	sharedOptions := SharedSyncOptions{OverrideConfigs: opts.OverrideConfigs, FillMissingPaths: opts.FillMissingPaths, ReinitPaths: opts.ReinitPaths}
	effectiveRules, err := reviewConfiguration(proj, dep, action, sharedOptions)
	if err != nil {
		return nil, err
	}

	var logBuf strings.Builder
	var logMu sync.Mutex
	// emit 接受阶段、格式字符串和可变参数，无返回值。构建的标准输出与错误流可能并发，写日志时串行。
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

	// 构建完成之前没有可引用的产物或目录，不能把请求中的候选 ID 和当前时间写成实际目标。
	rel, err := e.Store.CreateRelease(deploymodel.Release{DeploymentID: dep.ID, Action: action, Status: "running"})
	if err != nil {
		return nil, err
	}
	stage := "artifact"
	var report delivery.RecoveryReport
	uncertain := false
	restored := ""
	// finishFail 接受原始错误，返回发布流水和合并错误。已恢复时仍保留原发布的失败结论。
	finishFail := func(cause error) (*deploymodel.Release, error) {
		// 登记应答丢失时必须保留待核实状态，即使还没收到第一次业务写入的结果。
		uncertain = uncertain || errors.Is(cause, targetguard.ErrStepUnknown)
		report.Failure = stage
		rel.Recovery = &report
		emit(stage, "部署失败: %v", cause)
		status, runtime := delivery.Failure(dep.CurrentRelease, restored, uncertain)
		if status == "unverified" {
			emit("verify", "%s", runtime.Message)
			cause = fmt.Errorf("部署结果待核实: %w", cause)
		}
		rel.Status, rel.LogOutput = status, logBuf.String()
		return e.finishAttempt(*rel, dep, runtime, cause)
	}

	var client sshkit.Target
	defer func() {
		if client != nil {
			_ = client.Close()
		}
	}()

	// connectTarget 无参数，返回目标连接和连接错误。探测与正式传输共用相同的主机绑定。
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
		return sshkit.ConnectTarget(ctx, host.Connection(), 15*time.Second)
	}

	// 纯配置、存量服务和直接使用镜像时不选用本机产物。
	var artifact *deploymodel.Artifact
	isDockerImageOnly := dep.ProcessMode == "docker" && (dep.DockerConfig.DeployMode == "image" || (dep.DockerConfig.DeployMode == "" && strings.TrimSpace(dep.DockerConfig.Image) != "" && strings.TrimSpace(proj.LocalDir) == ""))
	if UsesPackage(proj, dep, action) {
		if opts.ArtifactID != "" && !opts.BuildNow {
			artifact, err = e.Store.GetArtifact(opts.ArtifactID)
			if err != nil {
				return finishFail(fmt.Errorf("找不到指定的本地产物包: %w", err))
			}
			if artifact == nil || artifact.ID != opts.ArtifactID {
				return finishFail(delivery.ErrReviewRequired)
			}

			if err = verifyReviewedPackage(ctx, artifact); err != nil {
				return finishFail(err)
			}
			emit("artifact", "选用本地产物库版本: %s (%s)", artifact.Version, formatBytes(artifact.SizeBytes))
		} else {
			var extraIgnores []string
			if len(effectiveRules) > 0 {
				stage = "probe"
				probeClient, pErr := connectTarget()
				if pErr != nil {
					return finishFail(pErr)
				}
				targetState := ProbeTargetSharedState(probeClient, dep, effectiveRules)
				extraIgnores = ComputePrePackExtraIgnores(effectiveRules, targetState, opts)
				hasBuildCmd := !opts.SkipBuild && strings.TrimSpace(opts.OverridePath) == "" && strings.TrimSpace(proj.BuildCommand) != ""
				if hasBuildCmd && !probeClient.IsLocal() {
					// 长时间构建可能让空闲连接失效，正式传输前重新连接。
					_ = probeClient.Close()
				} else {
					client = probeClient
				}
			}

			stage = "build"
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
		}
	} else if isDockerImageOnly {
		if img := strings.TrimSpace(dep.DockerConfig.Image); img != "" {
			emit("docker", "Docker 镜像部署模式，跳过本地构建与文件上传，目标镜像: %s", img)
		}
	}
	// 纯配置和存量服务没有新目录，沿用上次确认版本，首次未发布时保持空值。
	relVersion := dep.CurrentRelease
	resolved := *rel
	var transfer *deploymodel.Artifact
	if artifact != nil {
		stage = "artifact"
		if opts.Wave != nil {
			// 同批其他目标可能仍在传输，只有整批结束后调度器才能移除副本。
			transfer, err = opts.Wave.transfer(ctx, artifact, proj.ID, host.TargetPlatform())
		} else {
			transfer, err = preparePackageTransfer(ctx, artifact, proj.ID, host.TargetPlatform())
			if err == nil {
				// 单项任务自己负责清理，连接、登记和授权失败也不能留下临时副本。
				defer os.Remove(transfer.FilePath)
			}
		}
		if err != nil {
			return finishFail(err)
		}
		relVersion = uniqueReleaseName(artifact.Version)
		resolved.ArtifactID = artifact.ID
	}
	resolved.Version = relVersion
	stage = "record"
	resolved.LogOutput = logBuf.String() + "[verify] 已登记目标，执行中断时请核对实际状态\n"
	// 在首次修改目标之前加密保存实际输入。只有最终成功提交的流水可进入配置历史。
	if err := e.Store.BindReleaseConfiguration(resolved, records.CaptureConfiguration(resolved.ID, dep, proj)); err != nil {
		return finishFail(err)
	}
	*rel = resolved
	stage = "connect"

	// 构建前已探测并保留的连接可以复用。
	if client == nil {
		client, err = connectTarget()
		if err != nil {
			return finishFail(err)
		}
	}

	// 连线和构建可能跨越授权或配置变化。登记目标占用前复核，不能把旧确认带到新主机或已更名的环境。
	if err := e.confirmDeployment(ctx, dep); err != nil {
		return finishFail(err)
	}
	// 目标上的首次写入之前先登记原请求，避免另一台设备重复传输、切换或激活。
	claim, claimErr := targetguard.Acquire(ctx, client, dep.ID, true)
	if claimErr != nil {
		uncertain = true
		return finishFail(claimErr)
	}
	// 无参收尾在关闭连接前写入目标回执。失败合并进返回错误，禁止后台自动重试。
	defer func() {
		if claim != nil {
			resultErr = finishTargetClaim(claim, result, resultErr)
		}
	}()
	// 其他设备可能已切换版本。传输、增量复用和共享文件写入都必须以最后确认的目录为基准。
	// 无参数，返回来源目录不符或读取失败错误。首次发布允许备份历史普通目录，禁止接管未登记的链接。
	checkSource := func() error {
		if dep.ProcessMode == "legacy" || isDockerImageOnly {
			return nil
		}
		if dep.CurrentRelease != "" {
			return verifyCurrent(client, depDir, dep.CurrentRelease)
		}
		if artifact != nil {
			if _, err := runDirScript(client, depDir, "[ ! -L "+sshkit.ShellQuote(path.Join(depDir, "releases"))+" ] && [ ! -L "+sshkit.ShellQuote(path.Join(depDir, "current"))+" ]"); err != nil {
				return delivery.ErrTargetChanged
			}
		}
		return nil
	}
	if err := checkSource(); err != nil {
		stage = "verify"
		uncertain = true
		report.Pointer = "unverified"
		return finishFail(err)
	}
	stage = "transfer"
	if err := claim.Enter(ctx, targetguard.Prepare); err != nil {
		return finishFail(err)
	}
	// 先读回目标登记，再允许定时计划传输。拒绝时不触碰目标业务目录，仍按原号留下受理记录。
	if err := e.authorizePrepared(ctx, client, claim, dep, artifact); err != nil {
		uncertain = true
		return finishFail(err)
	}
	// 包体已核验并登记，此后即使传输中断仍可从流水定位目标目录。
	if transfer != nil {
		if err := e.transferAndExtract(ctx, client, dep, proj, transfer, relVersion, opts.Incremental, emit); err != nil {
			return finishFail(err)
		}
	} else {
		// 无本机包时也需要共享配置目录。
		_, err := runDirScript(client, depDir, fmt.Sprintf("mkdir -p %s/shared %s/releases", sshkit.ShellQuote(depDir), sshkit.ShellQuote(depDir)))
		if err != nil {
			return finishFail(err)
		}
	}

	stage = "config"
	// 传输可能耗时，写入共享文件后才发现目标漂移会增加恢复风险。
	if err := e.confirmDeployment(ctx, dep); err != nil {
		return finishFail(err)
	}
	if err := checkSource(); err != nil {
		stage, uncertain, report.Pointer = "verify", true, "unverified"
		return finishFail(err)
	}
	if err := claim.Enter(ctx, targetguard.Configure); err != nil {
		return finishFail(err)
	}
	checkpoint, err := startConfigCheckpoint(client, depDir)
	if err != nil {
		return finishFail(err)
	}
	// 清理只在成功落库或文件已确认还原时执行。现场异常要保留两份证据，不能在 defer 中无条件删除。
	cleanupConfig := func() {
		if checkpoint.cleanup() != nil {
			emit("config", "配置暂存未清理，请核实 %s", checkpoint.work)
		}
	}
	// completeRestore 无参数，返回目标补偿登记错误。虚拟本机不写目标回执，不能显示为远端已确认。
	completeRestore := func() error {
		err := claim.CompleteRestore(ctx)
		if !client.IsLocal() {
			report.Receipt = "unverified"
			if err == nil {
				report.Receipt = "confirmed"
			}
		}
		return err
	}
	// restoreConfig 接收 expected（string，应仍生效的版本）和 restoreVersion（bool，是否接着恢复代码），返回补偿错误。
	// 先核实代码指向，避免把旧配置写入已被另一发布接管的站点。恢复文件不会重放钩子或数据库操作。
	restoreConfig := func(expected string, restoreVersion bool) error {
		if len(checkpoint.paths) > 0 {
			report.Files = "unverified"
		}
		if expected != "" && dep.ProcessMode != "legacy" && !isDockerImageOnly {
			if err := verifyCurrent(client, depDir, expected); err != nil {
				return err
			}
		} else if artifact != nil {
			link := sshkit.ShellQuote(path.Join(depDir, "current"))
			if _, err := runDirScript(client, depDir, "[ ! -e "+link+" ] && [ ! -L "+link+" ]"); err != nil {
				return errors.New("原指向无法核实，已暂停还原配置")
			}
		}
		// 配置补偿和发布主流程分别登记。只有目标仍认可当前占用，才允许修改现场。
		if err := claim.BeginRestore(ctx, targetguard.RestoreConfig); err != nil {
			return err
		}
		if err := checkpoint.restore(); err != nil {
			return err
		}
		if len(checkpoint.paths) > 0 {
			report.Files = "restored"
		}
		if checkpoint.sharedFileAttempted {
			report.SharedFiles = "restored"
		}
		// 不需要恢复版本时单独收尾。否则下一步登记会同时确认配置还原成功。
		if !restoreVersion {
			if err := completeRestore(); err != nil {
				return err
			}
		}
		cleanupConfig()
		emit("rollback", "已核对并还原本次登记的配置与共享文件，目录数据需单独核对")
		return nil
	}
	// failBeforeSwitch 接收 cause（配置或钩子错误），返回保留原失败原因的终态回执和恢复结果。
	failBeforeSwitch := func(cause error) (*deploymodel.Release, error) {
		if restoreErr := restoreConfig(dep.CurrentRelease, false); restoreErr != nil {
			emit("rollback", "配置还原未完成，保留现场 %s", checkpoint.work)
			cause = errors.Join(cause, restoreErr)
		}
		return finishFail(cause)
	}
	uncertain = true
	// 从写共享配置开始，即便 current 暂未切换，也不能推断运行中的旧版本没有受影响。
	configErr := e.syncSharedConfigs(client, checkpoint, proj, dep, relVersion, artifact != nil, sharedOptions, emit)
	// 记录尝试过的操作，即使响应在目标替换之后丢失，也不能把没有结果解释成没有变更。
	if checkpoint.sharedFileAttempted {
		report.SharedFiles = "unverified"
	}
	if checkpoint.directoryAttempted {
		report.SharedDirectory = "unverified"
	}
	if configErr != nil {
		return failBeforeSwitch(configErr)
	}

	stage = "hook"
	// 钩子可能有外部副作用，失败后保留证据，不自动重跑。
	if artifact != nil && strings.TrimSpace(proj.PostExtractCmd) != "" {
		if err := e.confirmDeployment(ctx, dep); err != nil {
			return failBeforeSwitch(err)
		}
		if err := checkSource(); err != nil {
			report.Pointer = "unverified"
			return failBeforeSwitch(err)
		}
		if err := claim.Enter(ctx, targetguard.Hook); err != nil {
			return finishFail(err)
		}
		releaseDir := path.Join(depDir, "releases", relVersion)
		// 钩子可输出完整环境、密钥及配置文件，禁止将原始输出送至实时日志、错误或终态回执。
		emit("hook", "执行部署后钩子，已隐藏命令输出")
		hookScript := fmt.Sprintf("set -e\ncd %s\n%s\n", sshkit.ShellQuote(releaseDir), proj.PostExtractCmd)
		if _, err := runDirStream(ctx, client, depDir, hookScript, nil); err != nil {
			return failBeforeSwitch(errors.New("部署后钩子执行失败，请在目标机核对"))
		}
	}

	stage = "switch"
	// 配置写入或钩子运行期间发生变化时，恢复仍属于本次操作的文件，不再切换或激活。
	if err := e.confirmDeployment(ctx, dep); err != nil {
		return failBeforeSwitch(err)
	}
	if err := checkSource(); err != nil {
		report.Pointer = "unverified"
		return failBeforeSwitch(err)
	}
	// 记录切换前真正指向的目录，恢复时再与本机上次确认的版本交叉核对。
	prevRelease := ""
	if artifact != nil {
		if err := claim.Enter(ctx, targetguard.Switch); err != nil {
			return finishFail(err)
		}
		releaseDir := path.Join(depDir, "releases", relVersion)
		currentLink := path.Join(depDir, "current")
		runUser := dep.RunUser
		if runUser == "" {
			runUser = host.Username
		}
		emit("switch", "核对并切换版本软链 current -> releases/%s...", relVersion)
		// 只允许替换仍指向已确认版本的链接。首次发布沿用旧目录备份逻辑，拒绝接管没有来源记录的链接。
		// 提权路径在递归调整权限前后各核对一次。备份移动只能在最后检查后执行一次。
		link, next := sshkit.ShellQuote(currentLink), sshkit.ShellQuote(releaseDir)
		source := fmt.Sprintf("prev=''\n[ ! -L %s ]\n", link)
		backup := fmt.Sprintf("if [ -e %s ]; then mv %s %s; fi\n", link, link, sshkit.ShellQuote(currentLink+".bak-"+relVersion))
		if dep.CurrentRelease != "" {
			old := sshkit.ShellQuote(path.Join(depDir, "releases", dep.CurrentRelease))
			source = fmt.Sprintf("[ -d %s ]\n[ ! -L %s ]\nprev=$(readlink %s)\n[ \"$prev\" = %s ]\n", old, old, link, old)
			backup = ""
		}
		guard := fmt.Sprintf("[ ! -L %s ]\n[ -d %s ]\n[ ! -L %s ]\n", sshkit.ShellQuote(path.Dir(releaseDir)), next, next) + source
		script := guard + backup +
			fmt.Sprintf("ln -sfn %s %s\nprintf '__DASHBORD_PREV__=%%s\\n' \"$prev\"\n", next, link)
		var out string
		if client.IsLocal() && sshkit.IsLocalPathUserWritable(depDir) && os.Geteuid() != 0 && (runUser == "" || runUser == host.Username) {
			out, err = client.Run("set -e\n" + script)
		} else {
			owner, dir := sshkit.ShellQuote(runUser), sshkit.ShellQuote(depDir)
			ownership := fmt.Sprintf("chown -R %s:%s %s 2>/dev/null || chown -R %s %s\n", owner, owner, dir, owner, dir)
			out, err = client.RunSudo("set -e\n" + guard + ownership + script)
		}
		if err != nil {
			report.Pointer = "unverified"
			emit("verify", "版本切换未确认，已保留目标配置现场 %s", checkpoint.work)
			return finishFail(errors.New("版本切换未确认，请核对原指向和目标目录"))
		}
		prevRelease = parsePrevRelease(out, path.Join(depDir, "releases"), relVersion)
		// 切换命令返回不等于目标仍在。缺少可信前版或读回不符时不启动未知代码，也不擅自修改现场。
		if prevRelease != dep.CurrentRelease || verifyCurrent(client, depDir, relVersion) != nil {
			report.Pointer = "unverified"
			return finishFail(errors.New("版本切换结果无法核实，已停止激活"))
		}
	}

	// recoverSwitch 接受切换后的错误。仅当本次链接仍在、旧版本可信时尝试一次恢复。
	// 返回原发布的失败流水和错误，恢复失败时保留两个版本及分阶段证据。
	recoverSwitch := func(cause error) (*deploymodel.Release, error) {
		emit(stage, "新版本未通过: %v", cause)
		if artifact != nil && prevRelease == "" && dep.CurrentRelease == "" {
			report.Pointer = "no_previous"
		} else if artifact != nil && prevRelease != dep.CurrentRelease {
			report.Pointer = "mismatch"
			emit("rollback", "切换前目录与上次确认版本不同，暂停自动回滚")
		} else if prevRelease != "" {
			report.Pointer = "unverified"
			rbErr := restoreConfig(relVersion, true)
			if rbErr == nil {
				rbErr = claim.BeginRestore(ctx, targetguard.RestoreVersion)
			}
			if rbErr == nil {
				rbErr = e.autoRollback(ctx, client, proj, dep, relVersion, prevRelease, &report, emit)
			}
			if rbErr == nil {
				rbErr = completeRestore()
			}
			if rbErr != nil {
				emit("rollback", "恢复版本 %s 失败: %v", prevRelease, rbErr)
				cause = errors.Join(cause, fmt.Errorf("自动回滚失败: %w", rbErr))
			} else {
				// 旧代码重新运行不代表共享配置或外部代理已恢复。缺少配置快照时不得声称完整恢复。
				if len(effectiveRules) == 0 && len(dep.ConfigFiles) == 0 && len(dep.EnvVars) == 0 && len(proj.DefaultEnvVars) == 0 && !dep.CaddyEnabled && strings.TrimSpace(proj.PostExtractCmd) == "" {
					restored = prevRelease
				}
				cause = fmt.Errorf("代码已切回 %s: %w", prevRelease, cause)
			}
		}
		// 纯配置或镜像交付没有新的版本目录。仍应恢复可核对的文件，但不能断言运行中的服务已重新加载旧配置。
		if artifact == nil && prevRelease == "" {
			if restoreErr := restoreConfig(dep.CurrentRelease, false); restoreErr != nil {
				cause = errors.Join(cause, restoreErr)
			}
		}
		if !checkpoint.finished {
			emit("verify", "请核对目标配置现场 %s", checkpoint.work)
		}
		return finishFail(cause)
	}
	stage = "activate"
	if err := claim.Enter(ctx, targetguard.Activate); err != nil {
		return finishFail(err)
	}
	// 切换后进程和代理都可能在写入部分状态后失败，统一进入受限恢复。
	if err := e.activateProcess(ctx, client, proj, dep, relVersion, action == "config_sync", emit); err != nil {
		return recoverSwitch(err)
	}
	// check 无参数，返回取消、探活或指向错误。代理与代码都通过核对后才允许释放旧配置。
	// 健康检查失败不把应用日志复制进发布记录，避免服务输出含有环境变量、请求头或连接凭据。
	check := func() error {
		stage = "health"
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := e.runHealthCheck(ctx, client, dep, emit); err != nil {
			return err
		}
		if relVersion != "" && dep.ProcessMode != "legacy" && !isDockerImageOnly {
			stage = "verify"
			if err := verifyCurrent(client, depDir, relVersion); err != nil {
				report.Pointer = "unverified"
				return err
			}
		}
		return ctx.Err()
	}
	if dep.CaddyEnabled {
		stage = "caddy"
		// 代理重载和检查由适配器共同决定是否恢复，合并登记避免把回执断线误当成探活失败而修改代理。
		if err := claim.Enter(ctx, targetguard.Proxy); err != nil {
			return finishFail(err)
		}
		err = e.applyProxy(ctx, client, dep, emit, check)
		if err != nil {
			report.Proxy = caddy.RecoveryState(err)
		}
	} else {
		stage = "verify"
		if err := claim.Enter(ctx, targetguard.Verify); err != nil {
			return finishFail(err)
		}
		err = check()
	}
	if err != nil {
		return recoverSwitch(err)
	}
	stage = "record"
	if err := claim.Enter(ctx, targetguard.Record); err != nil {
		return finishFail(err)
	}
	// 在历史清理和成功通知之前提交，记录失败时保留旧目录供人工恢复。
	rel.Status, rel.LogOutput = "success", logBuf.String()
	msg := "部署完成"
	if relVersion != "" {
		msg += "，当前版本 " + relVersion
	}
	saved, err := e.finishAttempt(*rel, dep, &delivery.Runtime{Version: relVersion, Status: "running", Message: msg, Deployed: true}, nil)
	if err != nil {
		emit("verify", "回执异常，保留配置现场 %s", checkpoint.work)
		return saved, err
	}
	cleanupConfig()

	// 仅在确认提交成功后按保留数清理，排除本次生效目录。
	if artifact != nil && proj.KeepReleases > 0 {
		// 保留数为一或上次发生回滚时，最近修改的目录未必是可恢复目录，必须单独保留切换前的实际指向。
		// 清单使用相对路径，清理前重新核对根目录和当前版本。人工切换后不能继续按旧计划删除。
		pruneScript := releaseDirectoryScript(depDir) + fmt.Sprintf(` | tail -n +%d | while IFS= read -r old_dir; do
  old_name=${old_dir#./}
  case "$old_name" in ""|.|..|*/*) continue ;; esac
  [ ! -L "$root" ] && [ "$(readlink %s)" = %s ] || exit 1
  if [ "$old_name" != %s ] && [ "$old_name" != %s ] && [ ! -L "$root/$old_name" ]; then
    rm -rf -- "$root/$old_name"
  fi
done
`, proj.KeepReleases+1, sshkit.ShellQuote(path.Join(depDir, "current")), sshkit.ShellQuote(path.Join(depDir, "releases", relVersion)), sshkit.ShellQuote(relVersion), sshkit.ShellQuote(prevRelease))
		_, _ = runDirScript(client, depDir, pruneScript)
	}

	// 只有目标也确认终态后才通知任务成功。收尾失联不得让延迟函数再次尝试。
	receiptErr := finishTargetClaim(claim, saved, nil)
	claim = nil
	if receiptErr != nil {
		return saved, receiptErr
	}
	emit("done", "%s", msg)
	return saved, nil
}

// parsePrevRelease 从 out（切换输出）中提取 releasesDir 下的上一版本，三个参数均为 string。
// 返回可恢复的目录名。缺失、目录越界或与 newRelease 相同时返回空串，无异常。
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

// autoRollback 通过 ctx（context.Context）、client（sshkit.Target）和 proj、dep（项目与实例指针）恢复代码。
// attempted、prevRelease 分别为本次与上一目录名（string），report（*delivery.RecoveryReport）保存各项核对结论，emit 回调记录阶段日志。
// 返回文件保留、共享路径、指向、进程或二次探活错误，失败后不再递归尝试。
func (e *Engine) autoRollback(ctx context.Context, client sshkit.Target, proj *records.Project, dep *deploymodel.Deployment, attempted, prevRelease string, report *delivery.RecoveryReport, emit func(stage, format string, args ...any)) error {
	emit("rollback", "新版本未通过，正在自动回滚到上一个版本 %s...", prevRelease)
	depDir := dep.EffectiveRemoteDir()
	targetDir := path.Join(depDir, "releases", prevRelease)
	currentLink := path.Join(depDir, "current")
	// 还原文件与进入版本补偿之间可能发生人工切换，此时不能从未知版本复制运行文件。
	if err := verifyCurrent(client, depDir, attempted); err != nil {
		return err
	}
	// 先确认旧目录仍存在，避免共享路径初始化把已清理版本重新建成空目录。
	if _, err := runDirScript(client, depDir, fmt.Sprintf("[ -d %s ] && [ ! -L %s ]", sshkit.ShellQuote(targetDir), sshkit.ShellQuote(targetDir))); err != nil {
		return fmt.Errorf("上一版本目录不可用: %w", err)
	}
	curManifest := readTargetManifest(client, depDir, path.Join(currentLink, ".manifest.json"))
	targetManifest := readTargetManifest(client, depDir, path.Join(targetDir, ".manifest.json"))
	if err := e.preserveRuntimeFiles(ctx, client, proj, dep, curManifest, targetManifest, targetDir, emit); err != nil {
		return fmt.Errorf("保留运行文件失败: %w", err)
	}
	if err := e.syncSharedPaths(client, proj, dep, prevRelease, true, SharedSyncOptions{}, nil, emit); err != nil {
		return fmt.Errorf("恢复共享路径失败: %w", err)
	}

	// 准备共享路径期间可能已有人切换版本，执行切换的脚本再次校验来源，缩短竞态窗口。
	script := fmt.Sprintf("set -e\n[ ! -L %s ]\n[ -d %s ]\n[ ! -L %s ]\n[ \"$(readlink %s)\" = %s ]\nln -sfn %s %s\n", sshkit.ShellQuote(path.Dir(targetDir)), sshkit.ShellQuote(targetDir), sshkit.ShellQuote(targetDir), sshkit.ShellQuote(currentLink), sshkit.ShellQuote(path.Join(depDir, "releases", attempted)), sshkit.ShellQuote(targetDir), sshkit.ShellQuote(currentLink))
	if out, err := runDirScript(client, depDir, script); err != nil {
		return fmt.Errorf("%w (%s)", err, strings.TrimSpace(out))
	}
	// 先确认切回，避免错误目录被激活。即使二次探活失败，也要保留这次切换的实际结果。
	if err := checkRollbackPointer(client, depDir, prevRelease, report); err != nil {
		return err
	}
	report.Activation = "unverified"
	if err := e.activateProcess(ctx, client, proj, dep, prevRelease, false, emit); err != nil {
		// 激活失败也可能改变当前指向。保留初始错误，独立刷新指向证据，不补发激活命令。
		return errors.Join(err, checkRollbackPointer(client, depDir, prevRelease, report))
	}
	report.Activation = "completed"
	// 代理适配器独立补偿，此处不能再次下发失败的新配置。
	if err := e.verifyRollbackHealth(ctx, client, dep, emit, report); err != nil {
		return errors.Join(err, checkRollbackPointer(client, depDir, prevRelease, report))
	}
	if err := checkRollbackPointer(client, depDir, prevRelease, report); err != nil {
		return err
	}
	emit("rollback", "代码指向已恢复至 %s，已执行配置的检查", prevRelease)
	return nil
}

// Rollback 在 ctx（context.Context）内切回 deploymentID 的 targetVersion（均为 string）。
// onLog 为可选日志回调。返回回执和校验、恢复或记录错误，不对无法核实的切换自动重试。
func (e *Engine) Rollback(ctx context.Context, deploymentID, targetVersion string, onLog func(stage, msg string)) (*deploymodel.Release, error) {
	return e.RollbackChecked(ctx, deploymentID, targetVersion, time.Time{}, onLog)
}

// confirmDeployment 接收 ctx（操作上下文）和 dep（进入执行器时的实例），返回取消、读取或目标变化错误。
// 只读查询不跨网络持锁。发布任务复核完整授权，内部清理等操作仍按原实例版本校验，不自动改绑主机。
func (e *Engine) confirmDeployment(ctx context.Context, dep *deploymodel.Deployment) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, ok := ctx.Value(confirmedScope{}).(map[string]TargetBinding); ok {
		return e.RecheckTarget(ctx, dep.ID)
	}
	current, err := e.Store.GetDeployment(dep.ID)
	if err != nil {
		return err
	}
	if current == nil || current.ID != dep.ID || current.HostMissing || current.HostID != dep.HostID ||
		current.ProjectID != dep.ProjectID || current.CurrentRelease != dep.CurrentRelease || !current.UpdatedAt.Equal(dep.UpdatedAt) {
		return delivery.ErrTargetChanged
	}
	return nil
}

// RollbackChecked 接收 ctx（上下文）、deploymentID、targetVersion（string，目标与历史版本）、expected（time.Time，授权版本）及 onLog（阶段回调）。
// 返回回滚流水及目标冲突、连接或执行错误。在实例锁内校验目标，未带版本的内部调用以锁内读取为准。
func (e *Engine) RollbackChecked(ctx context.Context, deploymentID, targetVersion string, expected time.Time, onLog func(stage, msg string)) (result *deploymodel.Release, resultErr error) {
	// 历史版本将参与目标目录拼接。先拒绝越界路径，沿用旧回滚入口的错误提示，避免把用户输入带入日志。
	if !delivery.ValidReleaseVersion(targetVersion) {
		return nil, errors.New("无效的回滚目标版本")
	}
	unlock, err := e.lockDeployment(deploymentID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	// 从读取目标前保护到发布终态和出站登记结束。只保护最后一次写入会让实际远端动作失去本机回执。
	finishOperation, err := e.Store.BeginDeploymentOperation()
	if err != nil {
		return nil, err
	}
	defer finishOperation()
	dep, err := e.Store.GetDeployment(deploymentID)
	if err != nil {
		return nil, err
	}
	if !expected.IsZero() && !expected.Equal(dep.UpdatedAt) {
		return nil, delivery.ErrTargetChanged
	}
	if err := e.checkActivation(ctx, dep); err != nil {
		return nil, err
	}
	proj, err := e.Store.GetProject(dep.ProjectID)
	if err != nil {
		return nil, err
	}
	// 回滚开始时目标可能已经不在最近两版内。直到本机回执提交后才能按新的实际指向清理。
	defer e.retainProject(proj)()
	host, err := e.Store.GetHost(dep.HostID)
	if err != nil {
		return nil, err
	}
	// 已取得实例锁并重读主机和项目，确认后如发生环境改名或执行目标改变，不能进入远端操作。
	if err := checkConfirmation(ctx, dep, proj, host); err != nil {
		return nil, err
	}
	depDir := dep.EffectiveRemoteDir()

	var logBuf strings.Builder
	// emit 接受阶段、格式字符串及格式参数，无返回值。保留手工回滚的现场证据。
	emit := func(stage, format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		logBuf.WriteString(fmt.Sprintf("[%s] [%s] %s\n", time.Now().Format("15:04:05"), stage, msg))
		if onLog != nil {
			onLog(stage, msg)
		}
	}

	rel, err := e.Store.CreateRelease(deploymodel.Release{
		DeploymentID: dep.ID,
		Version:      targetVersion,
		Action:       "rollback",
		Status:       "running",
	})
	if err != nil {
		return nil, err
	}
	uncertain := false
	stage := "connect"
	report := &delivery.RecoveryReport{}
	rel.Recovery = report
	// fail 接受原始错误并返回失败回执与合并错误。改动共享文件后不再假定旧状态保持完好。
	fail := func(cause error) (*deploymodel.Release, error) {
		report.Failure = stage
		uncertain = uncertain || errors.Is(cause, targetguard.ErrStepUnknown)
		status, runtime := delivery.Failure(dep.CurrentRelease, "", uncertain)
		if uncertain {
			cause = fmt.Errorf("结果待核实: %w", cause)
		}
		emit("error", "回滚失败: %v", cause)
		rel.Status, rel.LogOutput = status, logBuf.String()
		return e.finishAttempt(*rel, dep, runtime, cause)
	}

	if model.IsLocalHostID(dep.HostID) {
		emit("local", "在本机目录 %s 执行版本回滚 -> %s...", depDir, targetVersion)
	} else {
		emit("ssh", "连接目标机 %s 执行版本回滚 -> %s...", host.Name, targetVersion)
	}
	client, err := sshkit.ConnectTarget(ctx, host.Connection(), 12*time.Second)
	if err != nil {
		return fail(err)
	}
	defer client.Close()

	// 回滚与普通发布使用相同目标占用，当前设备的本机任务锁无法排除另一台设备。
	stage = "verify"
	claim, claimErr := targetguard.Acquire(ctx, client, dep.ID, true)
	if claimErr != nil {
		uncertain = true
		return fail(claimErr)
	}
	// 无参收尾只写本次回滚结果，无额外返回值，目标回执失败合入调用错误。
	defer func() {
		if claim != nil {
			resultErr = finishTargetClaim(claim, result, resultErr)
		}
	}()
	targetDir := path.Join(depDir, "releases", targetVersion)
	currentLink := path.Join(depDir, "current")
	// 待核实的实例可能已不指向本机上次确认的版本。先捕获实际指向，随后只允许覆盖同一现场。
	// 目标名只作单个路径参数，不能把目录检查的错误输出拼进脚本或发布日志。
	target, link := sshkit.ShellQuote(targetDir), sshkit.ShellQuote(currentLink)
	// 目录本身可能仍是普通目录，但上层 releases 已被换成链接。准备和实际切换时都必须拒绝。
	checkTarget := fmt.Sprintf("set -e\n[ ! -L %s ]\n[ -d %s ]\n[ ! -L %s ]\n", sshkit.ShellQuote(path.Dir(targetDir)), target, target)
	out, err := runDirScript(client, depDir, checkTarget+fmt.Sprintf("if [ -L %s ]; then readlink %s; else [ ! -e %s ]; fi", link, link, link))
	if err != nil {
		return fail(errors.New("历史版本目录或当前指向不可用"))
	}
	prior := strings.TrimSuffix(strings.TrimSuffix(out, "\n"), "\r")
	sourceGuard := fmt.Sprintf("[ ! -e %s ]\n[ ! -L %s ]\n", link, link)
	if prior != "" {
		if strings.ContainsAny(prior, "\r\n") || path.Dir(prior) != path.Join(depDir, "releases") || path.Clean(prior) != prior {
			report.Pointer = "mismatch"
			return fail(errors.New("当前版本指向不在受管目录内"))
		}
		sourceGuard = fmt.Sprintf("[ \"$(readlink %s)\" = %s ]\n", link, sshkit.ShellQuote(prior))
	}
	curManifest := readTargetManifest(client, depDir, path.Join(currentLink, ".manifest.json"))
	targetManifest := readTargetManifest(client, depDir, path.Join(targetDir, ".manifest.json"))
	// 远端历史目录的读取可能耗时。首次修改共享文件前确认实例仍为用户选中的配置。
	if err := e.confirmDeployment(ctx, dep); err != nil {
		return fail(err)
	}
	stage = "config"
	uncertain = true
	if err := claim.Enter(ctx, targetguard.Configure); err != nil {
		return fail(err)
	}
	if err := e.preserveRuntimeFiles(ctx, client, proj, dep, curManifest, targetManifest, targetDir, emit); err != nil {
		return fail(err)
	}
	if err := e.syncSharedPaths(client, proj, dep, targetVersion, true, SharedSyncOptions{}, nil, emit); err != nil {
		return fail(err)
	}

	stage = "switch"
	if err := e.confirmDeployment(ctx, dep); err != nil {
		return fail(err)
	}
	if err := claim.Enter(ctx, targetguard.Switch); err != nil {
		return fail(err)
	}
	report.Pointer = "unverified"
	// 共享路径准备可能耗时，切换脚本再次核对来源和目标。执行应答丢失时不能再发一次切换。
	if _, err := runDirScript(client, depDir, checkTarget+sourceGuard+"ln -sfn "+target+" "+link+"\n"); err != nil {
		return fail(errors.New("回滚切换未确认，请检查目录与当前指向"))
	}
	if err := checkRollbackPointer(client, depDir, targetVersion, report); err != nil {
		return fail(err)
	}

	stage = "activate"
	if err := claim.Enter(ctx, targetguard.Activate); err != nil {
		// 目标占用已失效，不能沿用激活前的结论，也不能继续读写现场。
		report.Pointer = "unverified"
		return fail(err)
	}
	report.Activation = "unverified"
	if err := e.activateProcess(ctx, client, proj, dep, targetVersion, false, emit); err != nil {
		return fail(errors.Join(err, checkRollbackPointer(client, depDir, targetVersion, report)))
	}
	report.Activation = "completed"
	stage = "health"
	if err := claim.Enter(ctx, targetguard.Verify); err != nil {
		report.Pointer = "unverified"
		return fail(err)
	}
	if err := e.verifyRollbackHealth(ctx, client, dep, emit, report); err != nil {
		return fail(errors.Join(err, checkRollbackPointer(client, depDir, targetVersion, report)))
	}

	stage = "verify"
	if err := checkRollbackPointer(client, depDir, targetVersion, report); err != nil {
		return fail(err)
	}
	stage = "record"
	if err := claim.Enter(ctx, targetguard.Record); err != nil {
		return fail(err)
	}
	rel.Status, rel.LogOutput = "success", logBuf.String()
	saved, err := e.finishAttempt(*rel, dep, &delivery.Runtime{Version: targetVersion, Status: "running", Message: "已回滚至 " + targetVersion, Deployed: true}, nil)
	if err != nil {
		return saved, err
	}
	// 回滚成功通知同样等待目标端确认，失败只提示核实，不重做版本切换。
	receiptErr := finishTargetClaim(claim, saved, nil)
	claim = nil
	if receiptErr != nil {
		return saved, receiptErr
	}
	emit("done", "回滚成功！当前版本：%s", targetVersion)
	return saved, nil
}

// releaseDirectoryScript 接收 depDir（string，部署根目录），返回清单与清理共用的只读脚本，无外部错误。
// 缺少目录代表尚未发布，读取失败、链接或非目录会令脚本失败。清理也只能消费同一批普通目录。
func releaseDirectoryScript(depDir string) string {
	// 先按真实目录项过滤再排序。逐行通道不能表示换行文件名，提前排除，避免将其拆成多个候选版本。
	// 使用 ./ 前缀区分版本与连接提示，且不会将以短横线开头的文件名交给 ls 当作参数。
	return fmt.Sprintf(`set -e
export LC_ALL=C
root=%s
[ ! -L "$root" ]
[ ! -e "$root" ] || [ -d "$root" ] || exit 1
if [ -e "$root" ]; then
  cd "$root" || exit 1
  [ -r . ] && [ -x . ] || exit 1
  set --
  for item in ./*; do
    [ -d "$item" ] && [ ! -L "$item" ] || continue
    case "$item" in *[[:cntrl:]]*) continue ;; esac
    set -- "$@" "$item"
  done
  if [ "$#" -gt 0 ]; then ls -1td "$@"; fi
fi`, sshkit.ShellQuote(path.Join(depDir, "releases")))
}

// ListRemoteReleases 接收 ctx（上下文）与 deploymentID（实例标识），返回目标现存目录或读取错误。
// 内部调用不携带页面版本，读取期间仍核对实例，避免并发改绑后沿用旧清单。
func (e *Engine) ListRemoteReleases(ctx context.Context, deploymentID string) ([]string, error) {
	return e.ListRemoteReleasesChecked(ctx, deploymentID, time.Time{})
}

// ListRemoteReleasesChecked 接收 ctx（上下文）、deploymentID（实例标识）及 expected（授权时的实例版本）。
// 返回按修改时间倒序的可选目录或授权、连接、目录读取错误。网络等待前后分别只读查询，不持有数据库锁。
func (e *Engine) ListRemoteReleasesChecked(ctx context.Context, deploymentID string, expected time.Time) ([]string, error) {
	dep, err := e.Store.GetDeployment(deploymentID)
	if err != nil || dep == nil || dep.ID != deploymentID || dep.HostMissing || (!expected.IsZero() && !expected.Equal(dep.UpdatedAt)) {
		return nil, delivery.ErrTargetChanged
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
	client, err := sshkit.ConnectTarget(ctx, host.Connection(), 10*time.Second)
	if err != nil {
		return nil, err
	}
	defer client.Close()

	depDir := dep.EffectiveRemoteDir()
	script := releaseDirectoryScript(depDir)
	out, err := runDirStream(ctx, client, depDir, script, nil)
	if err != nil {
		return nil, errors.New("无法读取目标版本目录，请核对连接和权限")
	}
	if err := e.confirmDeployment(ctx, dep); err != nil {
		return nil, err
	}
	versions := make([]string, 0)
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(line, "./"); ok && delivery.ValidReleaseVersion(v) {
			versions = append(versions, v)
		}
	}
	return versions, nil
}

// transferAndExtract 接收 ctx（传输期限）、client（目标连接）、dep 与 proj（已核对的实例和项目）、
// artifact（执行私有的归档副本）、version（版本目录名）、incremental（是否尝试增量）及 emit（可选日志回调）。
// 返回清单、传输、解压或运行文件保留错误。全量和增量分支只读取相同的已核验副本。
func (e *Engine) transferAndExtract(
	ctx context.Context,
	client sshkit.Target,
	dep *deploymodel.Deployment,
	proj *records.Project,
	artifact *deploymodel.Artifact,
	version string,
	incremental bool,
	emit func(stage, format string, args ...any),
) error {
	if emit == nil {
		// 日志未接入时忽略阶段、格式和参数，无返回值或错误。
		emit = func(string, string, ...any) {}
	}
	depDir := dep.EffectiveRemoteDir()
	reused := make([]string, 0)
	changed := make(map[string]bool)
	uploadLocalPath := artifact.FilePath
	effectiveRules := deploystore.EffectiveSharedPaths(proj, dep)

	// 接收 relPath（相对路径），返回是否由共享配置独占，无异常。共享内容不能从当前版本硬链接复用。
	isInsideSharedPath := func(relPath string) bool {
		clean := strings.TrimPrefix(path.Clean("/"+relPath), "/")
		for _, sr := range effectiveRules {
			if clean == sr.Path || strings.HasPrefix(clean, sr.Path+"/") {
				return true
			}
		}
		return false
	}

	// 旧清单同时用于增量判定和运行文件保留，全量部署也需要读取。
	remoteManifest := readTargetManifest(client, depDir, path.Join(depDir, "current", ".manifest.json"))

	if incremental {
		// 内容摘要、修改时间或权限任一不同都要重新上传。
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
				deltaStat, err := os.Stat(tmpDeltaPath)
				if err != nil {
					return fmt.Errorf("读取增量包失败: %w", err)
				}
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
				// 清单漂移会影响共享路径和运行文件的处理，不能通过改用全量包绕过来源复核。
				if errors.Is(err, delivery.ErrReviewRequired) {
					return err
				}
				// 创建增量包失败时仍可传输同一次核验的全量副本，不能再复用旧文件。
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

	// 当前用户可写的本机目录直接解压，避免重复复制整包。
	if client.IsLocal() && sshkit.IsLocalPathUserWritable(depDir) {
		emit("extract", "直接解压到本地版本目录 %s（免 SFTP / 免 sudo）...", releaseDir)
		for _, d := range []string{filepath.Join(depDir, "shared"), filepath.Join(depDir, "releases")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return fmt.Errorf("创建本地部署目录失败: %w", err)
			}
		}
		// 新版本目录必须独占创建。即便短随机后缀碰撞，也不能覆盖历史目录或跟随已有链接。
		if info, err := os.Lstat(filepath.Dir(releaseDir)); err != nil || !info.IsDir() {
			return delivery.ErrTargetChanged
		}
		if err := os.Mkdir(filepath.FromSlash(releaseDir), 0o755); err != nil {
			return fmt.Errorf("无法独占创建本地版本目录: %w", err)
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
	// 无参数及返回值。无论传输或解压是否成功都尝试回收本次暂存目录，不覆盖原错误。
	defer func() {
		_, _ = client.Run("rm -rf " + sshkit.ShellQuote(stageDir))
	}()

	lastPct := -1
	// 进度回调接收 sent 和 total（int64，字节），无返回值。总量未知时不推测进度。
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

	// 用空字节分隔复用路径，减少远端命令长度。必须完整写入清单，否则缺失的文件也不会出现在增量包中。
	reuseScript := ""
	if len(reused) > 0 {
		listFile, err := os.CreateTemp("", "dashbord-reuse-*.list")
		if err != nil {
			return err
		}
		listPath := listFile.Name()
		defer os.Remove(listPath)
		for _, p := range reused {
			if _, err := listFile.WriteString(p + "\x00"); err != nil {
				_ = listFile.Close()
				return fmt.Errorf("写入复用文件清单失败: %w", err)
			}
		}
		if err := listFile.Close(); err != nil {
			return err
		}
		remoteList := path.Join(stageDir, "reuse.list")
		if err := client.UploadFile(ctx, listPath, remoteList, nil); err != nil {
			return fmt.Errorf("上传复用文件清单失败: %w", err)
		}
		qCur, qRel, qList := sshkit.ShellQuote(currentDir), sshkit.ShellQuote(releaseDir), sshkit.ShellQuote(remoteList)
		// 优先硬链接。跨设备或目标工具不支持时，重建本次版本目录并通过归档复制。
		reuseScript = fmt.Sprintf(`if ! (cd %s && xargs -0 -r cp -al --parents -t %s < %s) 2>/dev/null; then
  rm -rf %s && mkdir -p %s
  (cd %s && tar -cf - --null -T %s) | (cd %s && tar -xpf -)
fi
`, qCur, qRel, qList, qRel, qRel, qCur, qList, qRel)
	}

	emit("extract", "使用 sudo 提权解压到 %s...", releaseDir)
	extractScript := fmt.Sprintf(`set -e
mkdir -p %s/shared %s/releases
[ ! -L %s/releases ]
mkdir %s
%s
tar -xzf %s -C %s
rm -rf %s
`, sshkit.ShellQuote(depDir), sshkit.ShellQuote(depDir), sshkit.ShellQuote(depDir), sshkit.ShellQuote(releaseDir),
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

// syncSharedConfigs 接收目标连接、配置现场、项目和实例投影、版本目录、目录标记、共享规则及日志回调。
// 返回写入或挂接错误。环境与内联文件逐项保留现场，共享目录按用户确认的保护和初始化规则单独处理。
func (e *Engine) syncSharedConfigs(client sshkit.Target, checkpoint *configCheckpoint, proj *records.Project, dep *deploymodel.Deployment, relVersion string, hasReleaseDir bool, syncOpts SharedSyncOptions, emit func(stage, format string, args ...any)) error {
	effectiveShared := deploystore.EffectiveSharedPaths(proj, dep)
	// 先合并项目默认值和实例覆盖，使实际写入与预览采用同一顺序。
	mergedEnv := deploymodel.MergeEnvVars(proj.DefaultEnvVars, dep.EnvVars)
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
	if len(mergedEnv) > 0 {
		emit("config", "同步环境变量到 shared/.env（共 %d 项，其中服务默认 %d 项 / 实例覆盖 %d 项）",
			len(mergedEnv), len(proj.DefaultEnvVars), len(dep.EnvVars))
	}
	if err := checkpoint.write(".env", envBuf.String(), "0600"); err != nil {
		return err
	}

	// 复用同一份环境文件，避免容器编排从发布目录读到旧值。
	if dep.ProcessMode == "docker" && dep.DockerConfig.DeployMode == "compose" && hasReleaseDir && relVersion != "" {
		if err := checkpoint.linkReleaseFile(relVersion, ".env"); err != nil {
			return err
		}
	}

	// 先挂接持久化内容，内联文件若位于已有共享目录下就不再重复创建软链接。
	if err := e.syncSharedPaths(client, proj, dep, relVersion, hasReleaseDir, syncOpts, checkpoint, emit); err != nil {
		return err
	}

	for _, cf := range dep.ConfigFiles {
		relPath := strings.TrimPrefix(path.Clean("/"+strings.TrimSpace(cf.Path)), "/")
		if relPath == "" || relPath == "." {
			continue
		}
		emit("config", "正在同步实例内联配置文件")
		if err := checkpoint.write(relPath, cf.Content, "0644"); err != nil {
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
			if err := checkpoint.linkReleaseFile(relVersion, relPath); err != nil {
				return err
			}
		}
	}
	return nil
}

// BuildDockerRunCmd constructs the `docker run -d ...` shell command for image/dockerfile deployments.
func BuildDockerRunCmd(dep *deploymodel.Deployment, imageRef string) string {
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

// activateProcess 按 ctx（发布上下文）、client（目标连接）、proj（项目配置）与 dep（实例）激活目标。
// relVersion 为版本字符串，configSyncOnly 表示仅同步配置，emit 为日志回调。命令、能力或启动失败时返回错误。
func (e *Engine) activateProcess(ctx context.Context, client sshkit.Target, proj *records.Project, dep *deploymodel.Deployment, relVersion string, configSyncOnly bool, emit func(stage, format string, args ...any)) error {
	switch dep.ProcessMode {
	case "process":
		ctrl := e.ProcessCtrl
		if ctrl == nil {
			return errors.New("本机服务管理组件未启用，无法启动本机托管进程")
		}
		emit("process", "正在启动本机托管进程")
		var ref *deploymodel.ProjectRef
		if proj != nil {
			ref = &deploymodel.ProjectRef{ID: proj.ID, Name: proj.Name, DefaultEnvVars: proj.DefaultEnvVars}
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
			if _, err := runDirScript(client, depDir, full); err != nil {
				return errors.New("存量重启失败，请在目标机核对")
			}
		}
	case "static":
		emit("process", "前端静态站点无需启动后台守护进程")
	}
	return nil
}

// activateDocker 接收 ctx（执行上下文）、client（连接）、dep（实例）、relVersion（版本）、configSyncOnly（仅配置）和 emit（日志回调）。
// 返回构建或启动阶段的脱敏错误。容器工具可能回显带凭据的命令、构建参数和配置内容，只保留阶段提示。
func (e *Engine) activateDocker(ctx context.Context, client sshkit.Target, dep *deploymodel.Deployment, relVersion string, configSyncOnly bool, emit func(stage, format string, args ...any)) error {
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
		emit("docker", "正在使用 Docker Compose 启动项目")
		script := fmt.Sprintf(`set -e
cd %s
ln -sfn %s .env
docker compose -p %s -f %s up -d %s %s --remove-orphans
docker compose -p %s -f %s ps
`, sshkit.ShellQuote(workDir), sshkit.ShellQuote(envPath),
			sshkit.ShellQuote(cname), sshkit.ShellQuote(composeFile), buildFlag, pullFlag,
			sshkit.ShellQuote(cname), sshkit.ShellQuote(composeFile))
		if _, err := runDockerStream(ctx, client, script, nil); err != nil {
			return errors.New("Docker Compose 启动失败，请在目标机核对")
		}
		emit("docker", "Docker Compose 项目 %s 已启动", cname)
		return nil

	case "image":
		img := strings.TrimSpace(dc.Image)
		if img == "" {
			return fmt.Errorf("Docker 镜像模式必须填写镜像地址 (例如 nginx:alpine)")
		}
		if dc.PullAlways {
			emit("docker", "正在拉取最新镜像")
			if _, err := runDockerStream(ctx, client, "docker pull "+sshkit.ShellQuote(img), nil); err != nil {
				return errors.New("拉取 Docker 镜像失败，请在目标机核对")
			}
		}
		runCmd := BuildDockerRunCmd(dep, img)
		emit("docker", "正在重建并启动容器")
		script := fmt.Sprintf("set -e\ndocker rm -f %s >/dev/null 2>&1 || true\n%s\n", sshkit.ShellQuote(cname), runCmd)
		if _, err := runDockerStream(ctx, client, script, nil); err != nil {
			return errors.New("启动 Docker 容器失败，请在目标机核对")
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
				emit("docker", "正在构建 Docker 镜像")
				buildScript := fmt.Sprintf("set -e\ncd %s\ndocker build%s%s -f %s -t %s -t %s .\n",
					sshkit.ShellQuote(workDir), pullOpt, buildArgFlags.String(),
					sshkit.ShellQuote(dockerfile), sshkit.ShellQuote(imageTag), sshkit.ShellQuote(latestTag))
				if _, err := runDockerStream(ctx, client, buildScript, nil); err != nil {
					return errors.New("Docker 镜像构建失败，请在目标机核对")
				}
			} else {
				emit("docker", "复用已有镜像版本")
			}
		} else {
			// config_sync: reuse current version tag or latest
			if _, err := runDockerScript(client, "docker image inspect "+sshkit.ShellQuote(imageTag)+" >/dev/null 2>&1"); err != nil {
				imageTag = latestTag
			}
		}

		runCmd := BuildDockerRunCmd(dep, imageTag)
		emit("docker", "正在重建并启动容器")
		script := fmt.Sprintf("set -e\ndocker rm -f %s >/dev/null 2>&1 || true\n%s\n", sshkit.ShellQuote(cname), runCmd)
		if _, err := runDockerStream(ctx, client, script, nil); err != nil {
			return errors.New("启动 Docker 容器失败，请在目标机核对")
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
		return "", 0, errors.New("无效的 TCP 健康检查目标（示例 127.0.0.1:8080）")
	}
	return h, portNum, nil
}

// runHealthCheck 接收 ctx（取消信号）、client（目标）、dep（实例）和 emit（消息回调），返回配置、超时或取消错误。
// 本机和远端使用同一判断规则，任何日志都不携带原始探测 URL 和请求错误正文。
func (e *Engine) runHealthCheck(ctx context.Context, client sshkit.Target, dep *deploymodel.Deployment, emit func(stage, format string, args ...any)) error {
	return checkHealth(ctx, client, dep, emit, false)
}

// InspectHealth 接收 ctx（请求上下文）、client（目标连接）和 dep（授权的实例），返回单次检查分类，无原始错误。
// 主动巡检只发起一次探测，不执行部署的重试等待，也不记录可能含凭据的地址、命令、响应和请求错误。
func InspectHealth(ctx context.Context, client sshkit.Target, dep *deploymodel.Deployment) string {
	if dep.HealthCheckType == "" || dep.HealthCheckType == "none" {
		return "disabled"
	}
	if CheckHealthTarget(dep) != nil {
		return "invalid"
	}
	probe, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	// 丢弃阶段名、格式和参数，不返回值，不向调用方转发探测日志。
	silent := func(string, string, ...any) {}
	if err := checkHealth(probe, client, dep, silent, true); err != nil {
		if ctx.Err() != nil {
			return "unknown"
		}
		return "failed"
	}
	return "passed"
}

// checkHealth 接收 ctx（上下文）、client（目标）、dep（实例）、emit（日志回调）和 once（是否只测一次）。
// 返回地址、请求、取消或超时错误。单次检查与发布探活共享协议和成功条件，只有发布等待服务就绪。
func checkHealth(ctx context.Context, client sshkit.Target, dep *deploymodel.Deployment, emit func(string, string, ...any), once bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := CheckHealthTarget(dep); err != nil {
		return err
	}
	if dep.HealthCheckType == "" || dep.HealthCheckType == "none" {
		return nil
	}
	timeout := dep.HealthCheckTimeout
	if timeout <= 0 {
		timeout = 15
	}
	emit("health", "执行部署后健康检查 (%s，超时 %ds)...", dep.HealthCheckType, timeout)

	var tcpHost string
	var tcpPort int
	if dep.HealthCheckType == "tcp" {
		var err error
		tcpHost, tcpPort, err = parseTCPTarget(dep.HealthCheckTarget)
		if err != nil {
			return errors.New("无效的 TCP 健康检查地址")
		}
	}

	deadline := time.Now().Add(time.Duration(timeout) * time.Second)
	var lastErr string
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if client.IsLocal() {
			switch dep.HealthCheckType {
			case "http":
				targetURL := strings.TrimSpace(dep.HealthCheckTarget)
				hc := &http.Client{Timeout: 3 * time.Second}
				req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
				if reqErr != nil {
					return errors.New("无效的 HTTP 健康检查地址")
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
					lastErr = "HTTP 请求未完成"
				}
			case "tcp":
				addr := net.JoinHostPort(tcpHost, strconv.Itoa(tcpPort))
				dialer := net.Dialer{Timeout: 2 * time.Second}
				conn, dialErr := dialer.DialContext(ctx, "tcp", addr)
				if dialErr == nil {
					_ = conn.Close()
					emit("health", "健康检查通过！")
					return nil
				}
				lastErr = "TCP 连接失败"
			default:
				return nil
			}
		} else {
			var checkCmd string
			switch dep.HealthCheckType {
			case "http":
				checkCmd = fmt.Sprintf("curl -fsS --max-time 3 -- %s >/dev/null", sshkit.ShellQuote(dep.HealthCheckTarget))
			case "tcp":
				devTCP := fmt.Sprintf("/dev/tcp/%s/%d", tcpHost, tcpPort)
				checkCmd = fmt.Sprintf("bash -c %s 2>/dev/null", sshkit.ShellQuote("exec 3<>"+devTCP))
			default:
				return nil
			}
			// SSH 流式接口可响应取消；命令不向调用端传递响应内容。
			err := client.RunStream(ctx, checkCmd, nil)
			if err == nil {
				emit("health", "健康检查通过！")
				return nil
			}
			// 远端标准错误可能回显完整 URL 或认证信息，任务和运行状态只保留固定分类。
			lastErr = "远端检查未通过"
		}
		if once {
			return errors.New("本次健康检查未通过")
		}
		// 首次激活时服务可能尚未就绪，只在总时限内重试探活。取消立即停止等待，不再发起下一次请求。
		timer := time.NewTimer(min(800*time.Millisecond, time.Until(deadline)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return fmt.Errorf("健康检查在 %ds 内未通过: %s", timeout, lastErr)
}

// isSafeHostToken 接收 s（主机名或地址），返回能否作为 TCP 检查参数，无错误。禁止空串及命令控制字符。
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

// CleanupRemoteResources 接收 ctx（请求上下文）、dep（实例）与 opts（清理选项），返回已执行步骤及首个清理错误。
// 先处理服务，再处理站点和运行目录，避免停止失败后仍然删除文件。
func (e *Engine) CleanupRemoteResources(ctx context.Context, dep *deploymodel.Deployment, opts CleanupOptions) ([]string, error) {
	if !opts.CleanupService && !opts.CleanupCaddy && !opts.CleanupFiles {
		return nil, nil
	}
	// 单独调用清理也必须先取得写入资格，防止在恢复版本上执行旧实例的破坏性动作。
	finishOperation, err := e.Store.BeginDeploymentOperation()
	if err != nil {
		return nil, err
	}
	defer finishOperation()
	if err := e.confirmDeployment(ctx, dep); err != nil {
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
	client, err := sshkit.ConnectTarget(ctx, host.Connection(), 12*time.Second)
	if err != nil {
		return nil, fmt.Errorf("连接机器 %s 清理资源失败: %w", host.Name, err)
	}
	defer client.Close()

	depDir := dep.EffectiveRemoteDir()
	var logs []string
	if opts.CleanupService {
		switch dep.ProcessMode {
		case "process":
			// 无法确认已有服务已停止时保留运行目录，避免破坏仍然活跃的进程。
			if e.ProcessCtrl == nil && dep.LocalServiceID != "" {
				return logs, errors.New("本机服务管理组件未启用，无法清理托管进程")
			}
			if ctrl := e.ProcessCtrl; ctrl != nil {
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
				logs = append(logs, "已停止并卸载 "+svcmgr.Kind(client.Host())+" 服务: "+dep.ServiceName)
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

// PackMappingsToTarGz 接收 workDir（string，工作目录）、mappings（文件映射）、ignores（忽略规则）及 outPath（string，新包路径）。
// 返回清单、文件数和收集或封存错误。同名文件不可覆盖，调用方只登记成功封存的归档。
func PackMappingsToTarGz(workDir string, mappings []deploymodel.ArtifactMapping, ignores []string, outPath string) (map[string]string, int, error) {
	manifest, count, _, err := packMappingsToTarGz(workDir, mappings, ignores, outPath)
	return manifest, count, err
}

// packMappingsToTarGz 接收工作目录 workDir、文件映射 mappings、忽略规则 ignores 与新包路径 outPath。
// 返回内容清单、已打包和已忽略的数量、遍历或写入错误。每个目标文件至多写入一次。
func packMappingsToTarGz(workDir string, mappings []deploymodel.ArtifactMapping, ignores []string, outPath string) (map[string]string, int, int, error) {
	entries := make([]packedFileEntry, 0)
	indexByDest := make(map[string]int)
	ignoredCount := 0

	// 接收 entry（packedFileEntry，单项映射），无返回值或错误。后面的映射覆盖相同目标，根清单始终由打包器生成。
	addOrReplace := func(entry packedFileEntry) {
		entry.relDest = strings.TrimPrefix(path.Clean("/"+entry.relDest), "/")
		if entry.relDest == "" || entry.relDest == "." || entry.relDest == ".manifest.json" {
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

		// 解析映射根目录的实际路径，确保软链接指向的构建目录也能被遍历。
		walkRoot := src
		if resolved, rErr := filepath.EvalSymlinks(src); rErr == nil {
			walkRoot = resolved
		}

		// 接收 p（string，路径）、d（os.DirEntry，当前项）及 walkErr（遍历错误），返回跳过目录、读取失败或成功。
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

	// 独占新路径，防止并行构建发生名称碰撞时截断另一份已登记的归档。
	outFile, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return nil, 0, 0, err
	}
	manifest := make(map[string]string, len(entries))
	// 接收 tw（*tar.Writer，归档流），逐项生成实际写入的文件清单，返回首次读取、编码或写入错误。
	err = writePackageArchive(outFile, func(tw *tar.Writer) error {
		for _, entry := range entries {
			if err := writeFileToTar(tw, entry.absPath, entry.relDest, entry.info, entry.forceExec, manifest); err != nil {
				return err
			}
		}
		data, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			return err
		}
		if err := tw.WriteHeader(&tar.Header{Name: ".manifest.json", Size: int64(len(data)), Mode: 0o644, ModTime: time.Now()}); err != nil {
			return err
		}
		_, err = tw.Write(data)
		return err
	})
	if err != nil {
		return nil, 0, 0, err
	}
	return manifest, len(manifest), ignoredCount, nil
}

// writePackageArchive 接收 out（*os.File，本次独占创建的文件）和 write（写入归档成员的回调）。
// 返回正文、尾部或关闭错误。压缩数据可能到关闭时才真正落盘，必须按层结束并删除不完整的文件。
func writePackageArchive(out *os.File, write func(*tar.Writer) error) error {
	gz, err := gzip.NewWriterLevel(out, gzip.BestSpeed)
	if err == nil {
		tw := tar.NewWriter(gz)
		err = errors.Join(write(tw), tw.Close(), gz.Close())
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return errors.Join(err, os.Remove(out.Name()))
	}
	return nil
}

// BuildDeltaTarGz 接收 fullTarGzPath（string，已封存包）、changed（变更路径集合）和 manifest（原包清单）。
// 返回调用者负责移除的增量包路径，清单不一致或读写失败时返回错误，不留下可用的半成品。
func BuildDeltaTarGz(fullTarGzPath string, changed map[string]bool, manifest map[string]string) (string, error) {
	if manifest == nil {
		return "", delivery.ErrReviewRequired
	}
	inFile, err := os.Open(fullTarGzPath)
	if err != nil {
		return "", err
	}
	defer inFile.Close()
	gr, err := gzip.NewReader(inFile)
	if err != nil {
		return "", errors.Join(delivery.ErrReviewRequired, err)
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	tmpFile, err := os.CreateTemp("", "dashbord-delta-*.tar.gz")
	if err != nil {
		return "", err
	}
	// 接收 tw（*tar.Writer，增量归档），只写入指定成员和原始清单。返回读写、重复成员或来源差异错误。
	err = writePackageArchive(tmpFile, func(tw *tar.Writer) error {
		seen := make(map[string]bool, len(manifest))
		hasManifest := false
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return errors.Join(delivery.ErrReviewRequired, err)
			}
			// 本模块生成的归档只有规范化的普通文件。同名成员会令复用结果依赖解包顺序，必须停止。
			name := hdr.Name
			if hdr.Typeflag != tar.TypeReg || name != strings.TrimPrefix(path.Clean("/"+name), "/") || seen[name] {
				return delivery.ErrReviewRequired
			}
			if name == ".manifest.json" {
				// 根据已确认清单限定读取长度，不能依据归档头任意分配内存。按键值比对，允许历史格式的空白差异。
				expected, err := json.MarshalIndent(manifest, "", "  ")
				if err != nil || hasManifest || hdr.Size > int64(len(expected)) {
					return delivery.ErrReviewRequired
				}
				data, err := io.ReadAll(tr)
				var embedded map[string]string
				if err != nil || json.Unmarshal(data, &embedded) != nil || embedded == nil || !maps.Equal(embedded, manifest) {
					return delivery.ErrReviewRequired
				}
				hasManifest = true
				if err := tw.WriteHeader(hdr); err != nil {
					return err
				}
				if _, err := tw.Write(data); err != nil {
					return err
				}
				continue
			}
			if _, ok := manifest[name]; !ok {
				return delivery.ErrReviewRequired
			}
			seen[name] = true
			if !changed[name] {
				continue
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			// 正文复制失败时无法保证原包仍完整，禁止直接回退全量上传。
			if _, err := io.Copy(tw, tr); err != nil {
				return errors.Join(delivery.ErrReviewRequired, err)
			}
		}
		if !hasManifest || len(seen) != len(manifest) {
			return delivery.ErrReviewRequired
		}
		for name, required := range changed {
			if required && !seen[name] {
				return delivery.ErrReviewRequired
			}
		}
		// tar 结束标记早于 gzip 尾部。读至真正的流末尾，才能发现截断或校验失败。
		if _, err := io.Copy(io.Discard, gr); err != nil {
			return errors.Join(delivery.ErrReviewRequired, err)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return tmpFile.Name(), nil
}

// writeFileToTar 接收 tw（归档流）、absPath 和 relDest（源路径和目标相对路径）、info（文件快照）、
// forceExec（是否补执行权限）与 manifest（待填清单），返回源文件读取或归档写入错误。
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
	// 内容、修改时间或执行位发生变化时都必须重新传输，防止复用不可执行的旧文件。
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

// extractTarGzLocal 接收 srcPath 和 destDir（string，压缩包路径与目标目录）。
// 返回打开、解压或文件落盘错误。读取到压缩流末尾，避免截断包被登记为成功。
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
			if err = errors.Join(err, out.Close()); err != nil {
				return err
			}
		}
	}
	_, err = io.Copy(io.Discard, gr)
	return err
}

// extractZipLocal 接收 srcPath 和 destDir（string，上传文件和解压目录），返回打开、读取或落盘错误。
// 重新打包前必须保证每个成员已完整写入，避免缺失字节被计算为合法的新归档。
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
		if err = errors.Join(err, rc.Close(), out.Close()); err != nil {
			return err
		}
	}
	return nil
}

// detectGitCommit 接收 dir（本机工作目录），返回完整提交标识。无仓库或 Git 不可用时返回空串，不能伪造提交来源。
func detectGitCommit(dir string) string {
	if dir == "" {
		return ""
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return ""
	}
	cmd := exec.Command("git", "rev-parse", "--verify", "HEAD^{commit}")
	cmd.Dir = dir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	if err := cmd.Run(); err != nil {
		return ""
	}
	return strings.TrimSpace(buf.String())
}

// fileSHA256 接收 p（本机文件路径），返回完整十六进制内容摘要或打开、流式读取错误。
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
