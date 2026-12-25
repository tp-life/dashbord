package localsvc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// DeployProcess creates or updates the LocalService (kind="process") backing a local deployment,
// links its ID onto dep, and restarts the supervised process in <remote_dir>/current.
func (m *Module) DeployProcess(ctx context.Context, proj *ProjectRef, dep *Deployment) (string, error) {
	if dep == nil {
		return "", errors.New("部署实例不能为空")
	}
	execStart := strings.TrimSpace(dep.ExecStart)
	if execStart == "" {
		return "", errors.New("本机托管进程模式必须填写启动命令 (exec_start)")
	}
	depDir := dep.EffectiveRemoteDir()
	workDir := filepath.Join(depDir, "current")
	if st, err := os.Stat(workDir); err != nil || !st.IsDir() {
		return "", fmt.Errorf("本地部署运行目录不存在: %s", workDir)
	}

	var defaultEnv []EnvVar
	projName := dep.ProjectName
	projID := dep.ProjectID
	if proj != nil {
		defaultEnv = proj.DefaultEnvVars
		if proj.Name != "" {
			projName = proj.Name
		}
		if proj.ID != "" {
			projID = proj.ID
		}
	}
	mergedEnv := MergeEnvVars(defaultEnv, dep.EnvVars)

	svcName := strings.TrimSpace(projName)
	if svcName == "" {
		svcName = dep.ServiceName
	}
	if strings.TrimSpace(dep.InstanceName) != "" {
		svcName = fmt.Sprintf("%s (%s)", svcName, strings.TrimSpace(dep.InstanceName))
	}

	restartPolicy := "on-failure"
	if dep.AutoStart {
		restartPolicy = "always"
	}

	cfgPaths := make([]string, 0, 1+len(dep.ConfigFiles))
	envFile := filepath.Join(depDir, "shared", ".env")
	if strings.HasPrefix(envFile, "/") {
		cfgPaths = append(cfgPaths, envFile)
	}
	for _, cf := range dep.ConfigFiles {
		rel := strings.TrimPrefix(path.Clean("/"+strings.TrimSpace(cf.Path)), "/")
		if rel == "" || rel == "." {
			continue
		}
		full := filepath.Join(depDir, "shared", filepath.FromSlash(rel))
		if strings.HasPrefix(full, "/") {
			cfgPaths = append(cfgPaths, full)
		}
	}

	spec := LocalServiceSpec{
		Command:   execStart,
		Cwd:       workDir,
		Restart:   restartPolicy,
		AutoStart: dep.AutoStart,
	}
	if strings.TrimSpace(dep.LegacyLogPath) != "" {
		spec.LogPath = dep.LegacyLogPath
	}
	notes := "由项目本地部署托管 (" + dep.ServiceName + ")"

	var svc *LocalService
	if id := strings.TrimSpace(dep.LocalServiceID); id != "" {
		if existing, err := m.st.GetLocalService(id); err == nil && existing.Kind == LocalKindProcess {
			in := *existing
			in.Name = svcName
			if in.GroupName == "" || in.GroupName == "默认分组" {
				in.GroupName = "本地部署"
			}
			in.ProjectID = projID
			in.Spec = spec
			in.EnvVars = mergedEnv
			in.ConfigPaths = cfgPaths
			if strings.TrimSpace(in.Notes) == "" {
				in.Notes = notes
			}
			updated, uErr := m.st.UpdateLocalService(existing.ID, in)
			if uErr != nil {
				return "", uErr
			}
			svc = updated
		}
	}

	if svc == nil {
		created, err := m.st.CreateLocalService(LocalService{
			Name:        svcName,
			GroupName:   "本地部署",
			Kind:        LocalKindProcess,
			ProjectID:   projID,
			Spec:        spec,
			EnvVars:     mergedEnv,
			ConfigPaths: cfgPaths,
			Notes:       notes,
		})
		if err != nil {
			return "", err
		}
		svc = created
	}

	if dep.LocalServiceID != svc.ID {
		if err := m.setDeploymentLocalServiceID(dep.ID, svc.ID); err != nil {
			return "", err
		}
		dep.LocalServiceID = svc.ID
	}

	_ = m.sup.Stop(ctx, svc.ID)
	if err := m.sup.Start(svc); err != nil {
		return svc.ID, fmt.Errorf("启动本机托管进程失败: %w", err)
	}
	time.Sleep(150 * time.Millisecond)
	snap := m.sampleOne(ctx, svc, nil)
	m.kick()
	if snap != nil && snap.Status.State == StateFailed {
		errMsg := snap.Status.Error
		if errMsg == "" {
			errMsg = "进程启动后立即异常退出"
		}
		return svc.ID, fmt.Errorf("本机托管进程启动失败: %s", errMsg)
	}
	return svc.ID, nil
}

// ControlProcess executes start | stop | restart | enable | disable on a deployment's supervised process.
func (m *Module) ControlProcess(ctx context.Context, dep *Deployment, action string) error {
	if dep == nil {
		return errors.New("部署实例不能为空")
	}
	switch action {
	case "start", "stop", "restart", "enable", "disable":
	default:
		return fmt.Errorf("本机托管进程不支持操作: %s", action)
	}

	var svc *LocalService
	if id := strings.TrimSpace(dep.LocalServiceID); id != "" {
		s, err := m.st.GetLocalService(id)
		if err == nil {
			svc = s
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
	}

	if svc == nil {
		switch action {
		case "stop":
			return nil
		case "enable", "disable":
			return m.setDeploymentAutoStart(dep.ID, action == "enable")
		case "start", "restart":
			workDir := filepath.Join(dep.EffectiveRemoteDir(), "current")
			if st, err := os.Stat(workDir); err == nil && st.IsDir() {
				proj := m.projectRef(dep.ProjectID)
				_, dErr := m.DeployProcess(ctx, proj, dep)
				return dErr
			}
			return errors.New("该本地部署实例尚未发布产物，请先点击「发布」")
		}
	}

	if action == "enable" || action == "disable" {
		auto := action == "enable"
		in := *svc
		in.Spec.AutoStart = auto
		if auto {
			in.Spec.Restart = "always"
		} else {
			in.Spec.Restart = "on-failure"
		}
		updated, err := m.st.UpdateLocalService(svc.ID, in)
		if err != nil {
			return err
		}
		_ = m.setDeploymentAutoStart(dep.ID, auto)
		m.sampleOne(ctx, updated, nil)
		m.kick()
		return nil
	}

	p, ok := m.provider(LocalKindProcess)
	if !ok {
		return ErrUnsupported
	}
	if err := p.Control(ctx, svc, action); err != nil {
		return err
	}
	time.Sleep(200 * time.Millisecond)
	m.sampleOne(ctx, svc, nil)
	m.kick()
	return nil
}

// ProcessStatus reports the runtime status ("running" | "stopped" | "failed") and summary of dep's supervised process.
func (m *Module) ProcessStatus(ctx context.Context, dep *Deployment) (string, string) {
	if dep == nil || strings.TrimSpace(dep.LocalServiceID) == "" {
		return "stopped", "尚未部署本机托管进程"
	}
	svc, err := m.st.GetLocalService(dep.LocalServiceID)
	if err != nil {
		return "stopped", "本机托管进程未创建或已移除"
	}
	snap := m.sampleOne(ctx, svc, nil)
	autoTxt := "关闭"
	if svc.Spec.AutoStart {
		autoTxt = "开启"
	}
	switch snap.Status.State {
	case StateRunning:
		if snap.Status.MainPID > 0 {
			return "running", fmt.Sprintf("本机托管进程运行中 (PID %d, 自启: %s)", snap.Status.MainPID, autoTxt)
		}
		return "running", fmt.Sprintf("本机托管进程运行中 (自启: %s)", autoTxt)
	case StateStarting:
		msg := snap.Status.SubState
		if msg == "" {
			msg = "等待自动重启"
		}
		return "failed", "本机托管进程异常重启中: " + msg
	case StateFailed:
		if snap.Status.Error != "" {
			return "failed", "本机托管进程异常退出: " + snap.Status.Error
		}
		if snap.Status.ExitCode != nil {
			return "failed", fmt.Sprintf("本机托管进程异常退出 (退出码 %d)", *snap.Status.ExitCode)
		}
		return "failed", "本机托管进程异常退出"
	default:
		return "stopped", fmt.Sprintf("本机托管进程已停止 (自启: %s)", autoTxt)
	}
}

// RemoveProcess stops and deletes the LocalService linked with dep.
func (m *Module) RemoveProcess(ctx context.Context, dep *Deployment) error {
	if dep == nil {
		return nil
	}
	id := strings.TrimSpace(dep.LocalServiceID)
	if id == "" {
		return nil
	}
	_ = m.sup.Stop(ctx, id)
	if err := m.st.DeleteLocalService(id); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	m.sup.Forget(id)
	m.forgetSniff(id)
	m.forgetAbout(id)
	m.mu.Lock()
	delete(m.snaps, id)
	delete(m.hist, id)
	m.mu.Unlock()
	_ = m.setDeploymentLocalServiceID(dep.ID, "")
	return nil
}

// ProcessLogs opens a reader for the last n lines (and optional live tail) of dep's supervised process log.
func (m *Module) ProcessLogs(ctx context.Context, dep *Deployment, follow bool, n int) (io.ReadCloser, error) {
	if dep == nil || strings.TrimSpace(dep.LocalServiceID) == "" {
		return nil, errors.New("该本地部署实例尚未生成本机托管进程日志，请先执行一次发布")
	}
	svc, err := m.st.GetLocalService(dep.LocalServiceID)
	if err != nil {
		return nil, fmt.Errorf("未找到关联的本机服务记录: %w", err)
	}
	p, ok := m.provider(LocalKindProcess)
	if !ok {
		return nil, ErrUnsupported
	}
	return p.Logs(ctx, svc, follow, n)
}

func (m *Module) setDeploymentLocalServiceID(depID, svcID string) error {
	if m.Deployments == nil {
		return nil
	}
	return m.Deployments.SetDeploymentLocalServiceID(depID, svcID)
}

func (m *Module) setDeploymentAutoStart(depID string, on bool) error {
	if m.Deployments == nil {
		return nil
	}
	return m.Deployments.SetDeploymentAutoStart(depID, on)
}

func (m *Module) projectRef(projectID string) *ProjectRef {
	if m.Deployments == nil || projectID == "" {
		return nil
	}
	p, _ := m.Deployments.ProjectRef(projectID)
	return p
}
