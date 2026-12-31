// 发布身份回归使用临时本机静态站点、真实归档和独立 SQLite 库，不连接外部机器或启动系统服务。
package deployer_test

import (
	"context"
	"dashbord/modules/deploy/records"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/workbench/crypto"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/deploytest"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/monitor"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

// releaseFixture 以 t（*testing.T）创建隔离目录、数据库、静态站点和本地执行器。
// 返回执行器、存储、实例以及数据库文件名。环境、建库或初始化失败时终止测试。
func releaseFixture(t *testing.T) (*deployer.Engine, *deploytest.Records, *deploymodel.Deployment, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	cip, err := crypto.LoadOrCreate(filepath.Join(root, "test.key"))
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(root, "test.db")
	st := deploytest.OpenAt(t, db, cip)
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "index.html"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProject(records.Project{Name: "发布核对", Slug: "release-test", LocalDir: src, ServiceType: "static", BuildCommand: "printf built > index.html"})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(deploymodel.Deployment{ProjectID: p.ID, HostID: model.LocalHostID, ProcessMode: "static", RemoteDir: filepath.Join(root, "site")})
	if err != nil {
		t.Fatal(err)
	}
	return &deployer.Engine{Store: st, ArtifactsDir: filepath.Join(root, "artifacts")}, st, dep, db
}

// TestReleaseIdentityAfterRestart 用 t（*testing.T）重开数据库，逐次比对目录、产物和执行回执。
// 无返回值。任一阶段伪造版本、错记请求参数或丢失失败阶段均会使测试失败。
func TestReleaseIdentityAfterRestart(t *testing.T) {
	eng, st, dep, db := releaseFixture(t)
	var history []*deploymodel.Release
	var artifact, active string
	for _, step := range []string{"config_empty", "build", "selected", "config_sync", "missing"} {
		opts := deployer.DeployOptions{ArtifactID: "unused"}
		switch step {
		case "config_empty", "config_sync":
			opts.Action = "config_sync"
		case "build":
			opts.BuildNow = true
		case "selected":
			opts.ArtifactID = artifact
		}
		r, err := eng.Deploy(context.Background(), dep.ID, opts, nil)
		if r == nil || (err != nil) != (step == "missing") {
			t.Fatalf("%s: %+v %v", step, r, err)
		}
		history = append(history, r)
		switch step {
		case "missing":
			if r.Status != "failed" || r.ArtifactID != "" || r.Version != "" || !strings.Contains(r.LogOutput, "[artifact]") {
				t.Errorf("选包失败记录有误 %+v", r)
			}
		case "build", "selected":
			target, err := os.Readlink(filepath.Join(dep.RemoteDir, "current"))
			if err != nil {
				t.Fatal(err)
			}
			if r.Version == active || r.Version != filepath.Base(target) || r.ArtifactID == "" || r.ArtifactID == "unused" || step == "selected" && r.ArtifactID != artifact {
				t.Errorf("发布目标不一致 %+v %s", r, target)
			}
			artifact, active = r.ArtifactID, r.Version
		default:
			if r.ArtifactID != "" || r.Version != active {
				t.Errorf("纯配置凭空更换产物或版本 %q %q", r.ArtifactID, r.Version)
			}
		}
	}
	// 关闭唯一连接再重开。项目端口不会保留内存桩，通过降级列表读取部署自有的持久化指向。
	if err := st.Kernel.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := deploytest.OpenAt(t, db, st.Cipher)
	deps, err := reopened.ListDeployments(dep.ProjectID, "")
	if err != nil || len(deps) != 1 || deps[0].CurrentRelease != active {
		t.Fatalf("实例记录 %v %v", deps, err)
	}
	rows, err := reopened.ListReleases(dep.ID, 10)
	if err != nil || len(rows) != len(history) {
		t.Fatalf("发布记录数 %d %v", len(rows), err)
	}
	for i, got := range rows {
		want := history[len(history)-1-i]
		if got.ID != want.ID || got.Version != want.Version || got.ArtifactID != want.ArtifactID || got.Status != want.Status || got.LogOutput != want.LogOutput || got.FinishedAt == nil || want.FinishedAt == nil || !got.FinishedAt.Equal(*want.FinishedAt) {
			t.Errorf("%s 重启后回读 %s %q %q，返回 %s %q %q", want.Action, got.Status, got.Version, got.ArtifactID, want.Status, want.Version, want.ArtifactID)
		}
	}
}

// recoveryProcess 模拟一次激活失败，后续由同一控制器核对旧版本是否被重新启动。
type recoveryProcess struct {
	monitor.LocalProcessController
	calls       int
	breakShared bool
	stopped     bool
}

// CheckProcess 接收上下文及模拟实例，始终返回 nil，确保故障注入发生在切换之后。
func (c *recoveryProcess) CheckProcess(context.Context, *deploymodel.Deployment) error { return nil }

// DeployProcess 接受 ctx、项目引用和部署实例 dep。第一次返回激活失败，第二次返回模拟服务 ID。
// 共享路径用例仅改动临时站点，用普通文件阻断目录恢复。准备故障失败也返回错误。
func (c *recoveryProcess) DeployProcess(_ context.Context, _ *deploymodel.ProjectRef, dep *deploymodel.Deployment) (string, error) {
	c.calls++
	if c.calls > 1 {
		return "recovered", nil
	}
	if c.breakShared {
		dir := filepath.Join(dep.RemoteDir, "shared")
		if err := os.Rename(dir, dir+".saved"); err != nil {
			return "", err
		}
		if err := os.WriteFile(dir, []byte("blocked"), 0600); err != nil {
			return "", err
		}
	}
	return "", errors.New("注入激活失败")
}

// ProcessStatus 接收上下文和待核实实例，返回模拟进程状态及说明，无异常。
// 故障用例让启动接口成功但进程随即退出，验证不能只看启动请求的返回值。
func (c *recoveryProcess) ProcessStatus(_ context.Context, _ *deploymodel.Deployment) (string, string) {
	if c.stopped {
		return "stopped", ""
	}
	return "running", ""
}

// TestReleaseRecoveryEvidence 通过 t（*testing.T）注入切换后故障并读回软链、实例、回执和日志。
// 无返回值。恢复成功仍须标记本次发布失败，无法核实时不能把任何未经验证的版本宣称为正在运行。
func TestReleaseRecoveryEvidence(t *testing.T) {
	for _, scenario := range []string{"activate", "stopped", "proxy", "health", "unhealthy", "shared", "record", "rollback_record", "bind", "concurrent"} {
		// 子用例接受独立的 *testing.T，无返回值。每次用新的数据库和站点，避免故障污染其他用例。
		t.Run(scenario, func(t *testing.T) {
			eng, st, dep, _ := releaseFixture(t)
			first, err := eng.Deploy(t.Context(), dep.ID, deployer.DeployOptions{SkipBuild: true}, nil)
			if err != nil {
				t.Fatal(err)
			}
			ctrl := &recoveryProcess{breakShared: scenario == "shared", stopped: scenario == "stopped"}
			proxyCalls := 0
			switch scenario {
			case "activate", "shared", "stopped":
				dep.ProcessMode = "process"
				eng.ProcessCtrl = ctrl
				if ctrl.breakShared {
					dep.SharedDirs = []string{"data"}
				}
			case "proxy":
				dep.CaddyEnabled = true
				// 代理替身接受目标、实例及日志回调，返回固定错误，无系统级写入。
				eng.ApplyCaddy = func(sshkit.Target, *deploymodel.Deployment, func(string)) error {
					proxyCalls++
					return errors.New("注入代理失败")
				}
			case "health", "unhealthy":
				// 回环端点只在链接恢复且旧版本健康时返回 200。读链接失败也返回 503，无共享可变状态。
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					target, _ := os.Readlink(filepath.Join(dep.RemoteDir, "current"))
					if scenario == "unhealthy" || filepath.Base(target) != first.Version {
						w.WriteHeader(http.StatusServiceUnavailable)
					}
				}))
				defer srv.Close()
				dep.HealthCheckType, dep.HealthCheckTarget, dep.HealthCheckTimeout = "http", srv.URL, 1
			case "rollback_record":
				if _, err := eng.Deploy(t.Context(), dep.ID, deployer.DeployOptions{SkipBuild: true}, nil); err != nil {
					t.Fatal(err)
				}
			}
			// 前面的实际发版已改变实例版本。使用最新版本提交本用例的故障配置，模拟重新打开编辑器。
			current, err := st.GetDeployment(dep.ID)
			if err != nil {
				t.Fatal(err)
			}
			dep.UpdatedAt = current.UpdatedAt
			if _, err := st.UpdateDeployment(dep.ID, *dep); err != nil {
				t.Fatal(err)
			}
			// 仅在临时库注入约束失败，验证流水先更新、实例后更新时仍整笔回滚，失败证据能单独保存。
			switch scenario {
			case "record", "rollback_record":
				if _, err := st.Kernel.DB().Exec(`CREATE TRIGGER reject_runtime BEFORE UPDATE OF current_release ON deployments BEGIN SELECT RAISE(ABORT,'runtime failure'); END`); err != nil {
					t.Fatal(err)
				}
			case "bind":
				if _, err := st.Kernel.DB().Exec(`CREATE TRIGGER reject_binding BEFORE UPDATE OF artifact_id ON releases BEGIN SELECT RAISE(ABORT,'binding failure'); END`); err != nil {
					t.Fatal(err)
				}
			}
			done := false
			// 回调接收阶段与日志（string），无返回值。切换时模拟另一设备先写入实例版本，失败直接终止。
			onLog := func(stage, msg string) {
				if stage == "done" {
					done = true
				}
				if stage == "switch" && scenario == "concurrent" {
					if err := st.UpdateDeploymentRuntime(dep.ID, "other", "running", "", true); err != nil {
						t.Fatal(err)
					}
				}
			}
			var r *deploymodel.Release
			if scenario == "rollback_record" {
				r, err = eng.Rollback(t.Context(), dep.ID, first.Version, onLog)
			} else {
				r, err = eng.Deploy(t.Context(), dep.ID, deployer.DeployOptions{SkipBuild: true}, onLog)
			}
			if err == nil || done || r == nil || r.FinishedAt == nil {
				t.Fatalf("错误未传播 %v %+v done=%t", err, r, done)
			}
			target, err := os.Readlink(filepath.Join(dep.RemoteDir, "current"))
			if err != nil {
				t.Fatal(err)
			}
			wantStatus, wantTarget := "unverified", first.Version
			switch scenario {
			case "activate", "health", "bind":
				wantStatus = "failed"
			case "shared", "record", "concurrent":
				wantTarget = r.Version
			}
			if r.Status != wantStatus || filepath.Base(target) != wantTarget {
				t.Fatalf("软链 %s，流水 %+v", target, r)
			}
			if scenario == "activate" && ctrl.calls != 2 || scenario == "shared" && (ctrl.calls != 1 || !strings.Contains(r.LogOutput, "恢复共享路径失败")) || scenario == "proxy" && proxyCalls != 1 {
				t.Fatalf("恢复次数异常 %d %d %+v", ctrl.calls, proxyCalls, r)
			}
			actual, err := st.GetDeployment(dep.ID)
			if err != nil {
				t.Fatal(err)
			}
			if wantStatus == "unverified" && scenario != "concurrent" && actual.RuntimeStatus != "unknown" {
				t.Fatalf("仍报告运行 %s", actual.RuntimeStatus)
			}
			if scenario == "concurrent" && actual.CurrentRelease != "other" || scenario != "concurrent" && scenario != "rollback_record" && actual.CurrentRelease != first.Version || scenario == "rollback_record" && actual.CurrentRelease == first.Version {
				t.Fatalf("实例指向被覆盖 %s", actual.CurrentRelease)
			}
			rows, err := st.ListReleases(dep.ID, 1)
			if r.Recovery == nil || r.Recovery.Failure == "" {
				t.Fatalf("未记录失败阶段 %+v", r)
			}
			report := r.Recovery
			switch scenario {
			case "activate", "stopped":
				health := "process_running"
				if scenario == "stopped" {
					health = "process_stopped"
				}
				if report.Failure != "activate" || report.Pointer != "verified" || report.Health != health {
					t.Fatal(report)
				}
			case "health", "unhealthy":
				health := "passed"
				if scenario == "unhealthy" {
					health = "failed"
				}
				if report.Failure != "health" || report.Pointer != "verified" || report.Health != health {
					t.Fatal(report)
				}
			case "proxy":
				if report.Proxy != "unverified" || report.Failure != "caddy" {
					t.Fatal(report)
				}
			case "record", "rollback_record", "bind", "concurrent":
				if report.Failure != "record" {
					t.Fatal(report)
				}
			}
			if err != nil || len(rows) != 1 || rows[0].Recovery == nil || *rows[0].Recovery != *report || rows[0].ID != r.ID || rows[0].Status != r.Status || rows[0].LogOutput != r.LogOutput {
				t.Fatal(rows, err)
			}
		})
	}
}

// TestReleaseRejectsWrongArtifact 用 t（*testing.T）验证包归属、平台、目录前缀和本机内容。
// 无返回值。错误包不得被登记为实际目标，不得触碰部署目录。
func TestReleaseRejectsWrongArtifact(t *testing.T) {
	eng, st, dep, _ := releaseFixture(t)
	proj, err := st.GetProject(dep.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	built, err := eng.BuildAndArchiveWithOptions(t.Context(), proj, deployer.BuildOptions{SkipBuild: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, why := range []string{"project", "platform", "version", "digest", "missing"} {
		a := *built
		a.ID = ""
		a.Arch = "any"
		switch why {
		case "project":
			a.ProjectID = "other"
		case "platform":
			a.Arch = "unsupported"
		case "version":
			a.Version = "../other"
		case "digest":
			a.SHA256 = strings.Repeat("0", 64)
		case "missing":
			a.FilePath = filepath.Join(t.TempDir(), "missing")
		}
		bad, err := st.CreateArtifact(a)
		if err != nil {
			t.Fatal(err)
		}
		r, err := eng.Deploy(t.Context(), dep.ID, deployer.DeployOptions{ArtifactID: bad.ID}, nil)
		if err == nil || r == nil || r.Status != "failed" || r.ArtifactID != "" || r.Version != "" {
			t.Fatalf("%s %+v %v", why, r, err)
		}
		if _, err := os.Stat(dep.RemoteDir); !os.IsNotExist(err) {
			t.Fatalf("%s 部署目录被提前写入 %v", why, err)
		}
	}
}

// TestReleaseConfigDrift 使用 t（*testing.T）模拟人工改动软链后执行配置同步和整包发布。
// 无返回值。目标不一致时不得写入共享配置，也不能把新的软链目标视为已确认版本。
func TestReleaseConfigDrift(t *testing.T) {
	eng, st, dep, _ := releaseFixture(t)
	first, err := eng.Deploy(t.Context(), dep.ID, deployer.DeployOptions{SkipBuild: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(dep.RemoteDir, "releases", "manual")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(dep.RemoteDir, "current")
	if err := os.Remove(current); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, current); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dep.RemoteDir, "shared", ".env")
	if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := eng.Deploy(t.Context(), dep.ID, deployer.DeployOptions{Action: "config_sync"}, nil)
	if err == nil || r == nil || r.Status != "unverified" || r.Version != first.Version || r.ArtifactID != "" {
		t.Fatal(r, err)
	}
	r, err = eng.Deploy(t.Context(), dep.ID, deployer.DeployOptions{SkipBuild: true}, nil)
	if err == nil || r == nil || r.Status != "unverified" || r.Recovery == nil || r.Recovery.Pointer != "unverified" {
		t.Fatal("整包发布未阻止指向漂移", r, err)
	}
	if target, err := os.Readlink(current); err != nil || target != dir {
		t.Fatal("覆盖了人工切换的版本", target, err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "keep" {
		t.Fatal("共享配置被覆盖", err)
	}
	got, err := st.GetDeployment(dep.ID)
	if err != nil || got.RuntimeStatus != "unknown" || got.CurrentRelease != first.Version {
		t.Fatal(got, err)
	}
}

// TestRollbackPointerDuringFailedHealth 接收 t（*testing.T），无返回值。手动回滚探活期间丢失链接时，旧的切换证据不能继续标为已核实。
func TestRollbackPointerDuringFailedHealth(t *testing.T) {
	eng, st, dep, _ := releaseFixture(t)
	opts := deployer.DeployOptions{SkipBuild: true}
	first, err := eng.Deploy(t.Context(), dep.ID, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Deploy(t.Context(), dep.ID, opts, nil); err != nil {
		t.Fatal(err)
	}
	d, err := st.GetDeployment(dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(d.RemoteDir, "current")
	// 接收响应写入器和请求，无返回值。只删除已切回的测试链接，后续重试仅返回不可用。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if target, err := os.Readlink(link); err == nil && filepath.Base(target) == first.Version {
			if err := os.Remove(link); err != nil {
				t.Error(err)
			}
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	d.HealthCheckType, d.HealthCheckTarget, d.HealthCheckTimeout = "http", srv.URL, 1
	if _, err := st.UpdateDeployment(d.ID, *d); err != nil {
		t.Fatal(err)
	}
	r, err := eng.Rollback(t.Context(), d.ID, first.Version, nil)
	if err == nil || r == nil || r.Recovery == nil || r.Recovery.Failure != "health" ||
		r.Recovery.Health != "failed" || r.Recovery.Pointer != "unverified" {
		t.Fatal("回滚探活失败后未刷新指向", r, err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatal("意外重复切换", err)
	}
}

// TestFirstDeploymentAndManualRecovery 接收 t（*testing.T），无返回值。首次交付无旧版时不盲目重启，
// 随后手工切回时故障注入让启动成功但进程退出，任何误报健康或绕过目录检查均使测试失败。
func TestFirstDeploymentAndManualRecovery(t *testing.T) {
	eng, st, dep, _ := releaseFixture(t)
	ctrl := &recoveryProcess{stopped: true}
	eng.ProcessCtrl = ctrl
	dep.ProcessMode = "process"
	if _, err := st.UpdateDeployment(dep.ID, *dep); err != nil {
		t.Fatal(err)
	}
	first, err := eng.Deploy(t.Context(), dep.ID, deployer.DeployOptions{SkipBuild: true}, nil)
	if err == nil || first == nil || first.Status != "unverified" || first.Recovery == nil || first.Recovery.Pointer != "no_previous" || ctrl.calls != 1 {
		t.Fatalf("首次失败错误补偿 %+v %v", first, err)
	}
	// 临时目标上的伪历史目录指向库外，必须在激活前拒绝它。
	if err := os.Symlink(t.TempDir(), filepath.Join(dep.RemoteDir, "releases", "outside")); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Rollback(t.Context(), dep.ID, "outside", nil); err == nil || ctrl.calls != 1 {
		t.Fatal("回滚未阻止目录替换")
	}
	manual, err := eng.Rollback(t.Context(), dep.ID, first.Version, nil)
	if err == nil || manual == nil || manual.Status != "unverified" || manual.Recovery == nil || manual.Recovery.Failure != "health" ||
		manual.Recovery.Pointer != "verified" || manual.Recovery.Health != "process_stopped" || ctrl.calls != 2 {
		t.Fatalf("手工回滚误报健康 %+v %v", manual, err)
	}
}

// TestRollbackDirectoryScope 接收 t（*testing.T），无返回值。隔离目录模拟版本混入文件、链接、换行和重名。
// 验证清单读取与执行都拒绝改名或跟随链接，版本漂移、意外切换或在外部目录解压时终止测试。
func TestRollbackDirectoryScope(t *testing.T) {
	eng, _, dep, _ := releaseFixture(t)
	root := filepath.Join(dep.RemoteDir, "releases")
	for _, name := range []string{"正式 1", " 正式 1", "多行\n目录", "制表\t目录"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "文件"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "链接")); err != nil {
		t.Fatal(err)
	}
	list, err := eng.ListRemoteReleasesChecked(t.Context(), dep.ID, dep.UpdatedAt)
	if err != nil || len(list) != 1 || list[0] != "正式 1" {
		t.Fatal("目录读取错误", list, err)
	}
	if _, err := eng.ListRemoteReleasesChecked(t.Context(), dep.ID, dep.UpdatedAt.Add(-1)); err == nil {
		t.Fatal("接受了过期实例版本")
	}
	if rel, err := eng.Rollback(t.Context(), dep.ID, " 正式 1", nil); err == nil || rel != nil {
		t.Fatal("回滚改写了确认时的目录名", rel, err)
	}

	// 版本目录自身为普通目录时，上级链接同样不能被接管。移动只发生在本次临时站点内部。
	moved := root + "-moved"
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, root); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ListRemoteReleases(t.Context(), dep.ID); err == nil {
		t.Fatal("目录链接被当成有效清单")
	}
	if _, err := eng.Rollback(t.Context(), dep.ID, "正式 1", nil); err == nil {
		t.Fatal("允许回滚到链接下的目录")
	}
	if _, err := eng.Deploy(t.Context(), dep.ID, deployer.DeployOptions{SkipBuild: true}, nil); err == nil {
		t.Fatal("首次发布允许写入链接下的目录")
	}
	if rows, err := os.ReadDir(moved); err != nil || len(rows) != 6 {
		t.Fatal("链接外的目录被改写", rows, err)
	}
	if _, err := os.Lstat(filepath.Join(dep.RemoteDir, "current")); !os.IsNotExist(err) {
		t.Fatal("意外切换了当前版本", err)
	}
}
