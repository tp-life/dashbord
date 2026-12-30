// 宿主契约测试只连接临时本机进程，验证部署和本机服务在真实能力总线上的协作。
package contracts_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/deploy"

	"dashbord/internal/store"
	"dashbord/modules/deploy/deployer"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/monitor"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/localsvc"
	"dashbord/modules/projects"
)

// openHostStore 接收 t（测试对象），返回独立的旗舰存储。密钥或数据库初始化失败时中止测试，结束后关闭连接。
func openHostStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	// 临时宿主没有运行模块注册。串行执行所有者的版本迁移，每个版本的事务由内核管理。
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.MigrateModule("projects", (&projects.Module{}).Migrations()); err != nil {
		t.Fatal(err)
	}
	// 真实业务库由临时宿主提供。注册前串行安装部署所有者的版本，防止待办与恢复保护读到旧版表。
	if err := wb.MigrateModule("deploy", (&deploy.Server{}).Migrations()); err != nil {
		t.Fatal(err)
	}
	return st
}

// TestLocalDeploySupervisedProcessAndRollback 接收 t（测试对象），无返回值。真实注册后发布、回滚、控制或清理失败即报错。
func TestLocalDeploySupervisedProcessAndRollback(t *testing.T) {
	host := openHostStore(t)
	// 项目投影跟随该宿主的真实注册。进程能力在后面单独切换，不应隐式取得其他宿主的项目凭据。
	app, _ := moduletest.NewHost(t, "deploy", workbench.WithFeatures())
	host.SetModuleBroker(app.Broker())
	st := host.DeployRecords()
	dataDir := t.TempDir()

	localMod, err := localsvc.NewWithStore(host.LocalServicesStore(), filepath.Join(dataDir, "local"))
	if err != nil {
		t.Fatalf("localsvc.New: %v", err)
	}
	localMod.Start()
	t.Cleanup(func() { _ = localMod.Close() })

	eng := &deployer.Engine{
		Store:        st,
		ArtifactsDir: filepath.Join(dataDir, "artifacts"),
	}
	// 与旗舰一致，先注册部署再注册可选提供方，不手工注入进程控制器。
	if err := app.Register(deploy.NewServer(st, eng), projects.NewWithStore(host.ProjectsStore()), localMod); err != nil {
		t.Fatal(err)
	}
	if eng.ProcessCtrl == nil {
		t.Fatal("宿主未装配进程控制器")
	}

	port := freeLocalPort(t)
	srcDir := filepath.Join(t.TempDir(), "src-app")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeGoHTTPServerSource(t, srcDir, "v1", port)

	proj, err := host.ProjectsStore().CreateProject(projects.Project{
		Name:             "Local Supervised App",
		Slug:             "local-sup-app",
		ServiceType:      "binary",
		LocalDir:         srcDir,
		BuildCommand:     "go build -o server .",
		ArtifactMappings: []projects.ArtifactMapping{{Source: "server", Target: "server", Executable: true}},
		DefaultExecStart: "./server",
		DefaultEnvVars:   []projects.EnvVar{{Key: "APP_GREETING", Value: "from-project"}},
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	deployRoot := filepath.Join(dataDir, "apps", "local-sup-app")
	healthURL := fmt.Sprintf("http://127.0.0.1:%d/health", port)
	dep, err := st.CreateDeployment(deploymodel.Deployment{
		ProjectID:          proj.ID,
		HostID:             model.LocalHostID,
		RemoteDir:          deployRoot,
		ProcessMode:        "process",
		ServiceName:        "dashbord-local-sup-app",
		ExecStart:          "./server",
		AutoStart:          true,
		EnvVars:            []deploymodel.EnvVar{{Key: "APP_GREETING", Value: "hello-local"}},
		ConfigFiles:        []deploymodel.ConfigFile{{Path: "config.txt", Content: "cfg-alpha\n"}},
		HealthCheckType:    "http",
		HealthCheckTarget:  healthURL,
		HealthCheckTimeout: 10,
	})
	if err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// 首次发布在临时目录中执行，不需要管理员权限。
	rel1, err := eng.Deploy(ctx, dep.ID, deployer.DeployOptions{
		BuildNow: true,
		Action:   "deploy",
	}, nil)
	if err != nil {
		t.Fatalf("Deploy v1 failed: %v (logs:\n%s)", err, rel1Log(rel1))
	}
	if rel1.Status != "success" {
		t.Fatalf("expected success release, got %+v", rel1)
	}

	depAfterV1, err := st.GetDeployment(dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if depAfterV1.LocalServiceID == "" {
		t.Fatalf("expected LocalServiceID to be linked after process deploy")
	}
	svc, err := host.LocalServicesStore().GetLocalService(depAfterV1.LocalServiceID)
	if err != nil {
		t.Fatalf("GetLocalService(%s): %v", depAfterV1.LocalServiceID, err)
	}
	if svc.ProjectID != proj.ID || svc.GroupName != "本地部署" {
		t.Fatalf("unexpected linked LocalService metadata: %+v", svc)
	}

	bodyV1 := mustHTTPGet(t, healthURL)
	if bodyV1 != "v1|hello-local|cfg-alpha" {
		t.Fatalf("unexpected v1 HTTP response: %q", bodyV1)
	}

	// 通过同一宿主的控制器读取日志及巡检，两者都不能依赖进程级单例。
	stream, err := eng.ProcessCtrl.ProcessLogs(ctx, depAfterV1, false, 10)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(stream)
	_ = stream.Close()
	if err != nil || !strings.Contains(string(data), "local-demo-start") {
		t.Fatalf("日志读取失败 %q %v", data, err)
	}
	summary, err := monitor.InspectAllWithController(ctx, st, eng.ProcessCtrl)
	if err != nil || len(summary.Deployments) != 1 || summary.Deployments[0].RuntimeStatus != "running" {
		t.Fatalf("本机巡检失败 %v", err)
	}
	for _, action := range []string{"disable", "enable"} {
		updated, _, err := monitor.ControlDeploymentWithController(ctx, st, eng.ProcessCtrl, dep.ID, action)
		if err != nil {
			t.Fatal(err)
		}
		service, err := host.LocalServicesStore().GetLocalService(svc.ID)
		if err != nil || updated.AutoStart != (action == "enable") || updated.AutoStart != service.Spec.AutoStart {
			t.Fatalf("自启配置不一致 %s %v", action, err)
		}
	}
	// 相同设备上的第二个宿主没有服务提供方，不得借用第一个宿主的端口或删除仍在运行的目录。
	isolated, _ := moduletest.NewHost(t, "deploy", workbench.WithFeatures())
	other := &deployer.Engine{Store: st}
	if err := isolated.Register(deploy.NewServer(st, other)); err != nil {
		t.Fatal(err)
	}
	if status, _ := other.ProcessCtrl.ProcessStatus(ctx, depAfterV1); status != "unknown" {
		t.Fatalf("跨宿主读取到状态 %q", status)
	}
	// 预检失败不能创建流水，更不能切换当前版本或覆盖共享配置。
	if rel, err := other.Deploy(ctx, dep.ID, deployer.DeployOptions{Action: "config_sync"}, nil); err == nil || rel != nil {
		t.Fatalf("能力缺席时不应发布 %v", err)
	}
	if rel, err := other.Rollback(ctx, dep.ID, rel1.Version, nil); err == nil || rel != nil {
		t.Fatalf("能力缺席时不应回滚 %v", err)
	}
	if _, err := other.CleanupRemoteResources(ctx, depAfterV1, deployer.CleanupOptions{CleanupService: true, CleanupFiles: true}); err == nil {
		t.Fatal("能力缺席时不应继续清理")
	}
	if _, err := os.Stat(filepath.Join(deployRoot, "current")); err != nil {
		t.Fatal(err)
	}
	// 模拟并发请求拿着首次发布前的空绑定到达。它新登记的服务必须被补偿删除，不能启动或覆盖当前进程。
	stale := *depAfterV1
	stale.LocalServiceID = ""
	if _, err := eng.ProcessCtrl.DeployProcess(ctx, nil, &stale); err == nil {
		t.Fatal("过期绑定不应激活")
	}
	list, err := host.LocalServicesStore().ListLocalServices()
	if err != nil || len(list) != 1 || list[0].ID != svc.ID {
		t.Fatalf("并发绑定补偿错误 %v", err)
	}
	if err := st.BindLocalService(dep.ID, "", "another"); err == nil {
		t.Fatal("并发绑定不应覆盖已启动的服务")
	}
	if _, err := st.CreateDeployment(deploymodel.Deployment{ProjectID: proj.ID, HostID: model.LocalHostID, ProcessMode: "process", LocalServiceID: svc.ID, InstanceName: "伪造关联"}); err == nil {
		t.Fatal("创建实例时不应接受外部服务标识")
	}

	// 增量发布只更新同一服务，旧版本继续可回滚。
	time.Sleep(1100 * time.Millisecond) // 兼容按秒生成的旧版本号
	writeGoHTTPServerSource(t, srcDir, "v2", port)
	rel2, err := eng.Deploy(ctx, dep.ID, deployer.DeployOptions{
		BuildNow:    true,
		Incremental: true,
		Action:      "deploy",
	}, nil)
	if err != nil {
		t.Fatalf("Deploy v2 failed: %v (logs:\n%s)", err, rel1Log(rel2))
	}
	if bodyV2 := mustHTTPGet(t, healthURL); bodyV2 != "v2|hello-local|cfg-alpha" {
		t.Fatalf("unexpected v2 HTTP response: %q", bodyV2)
	}

	vers, err := eng.ListRemoteReleases(ctx, dep.ID)
	if err != nil {
		t.Fatalf("ListRemoteReleases: %v", err)
	}
	if len(vers) < 2 {
		t.Fatalf("expected at least 2 local release versions, got %v", vers)
	}

	// 回滚后通过实际响应验证服务和配置均已恢复。
	if _, err := eng.Rollback(ctx, dep.ID, rel1.Version, nil); err != nil {
		t.Fatalf("Rollback to %s failed: %v", rel1.Version, err)
	}
	if bodyRolled := mustHTTPGet(t, healthURL); bodyRolled != "v1|hello-local|cfg-alpha" {
		t.Fatalf("unexpected HTTP response after rollback: %q", bodyRolled)
	}

	// 通过正式巡检端口停止并重新启动已绑定的服务。
	depStopped, _, err := monitor.ControlDeploymentWithController(ctx, st, eng.ProcessCtrl, dep.ID, "stop")
	if err != nil {
		t.Fatalf("ControlDeployment stop: %v", err)
	}
	if depStopped.RuntimeStatus != "stopped" {
		t.Fatalf("expected RuntimeStatus='stopped', got %q", depStopped.RuntimeStatus)
	}
	if _, _, err := monitor.ControlDeploymentWithController(ctx, st, eng.ProcessCtrl, dep.ID, "start"); err != nil {
		t.Fatalf("ControlDeployment start: %v", err)
	}
	if bodyRestarted := mustHTTPGet(t, healthURL); bodyRestarted != "v1|hello-local|cfg-alpha" {
		t.Fatalf("unexpected HTTP response after restart: %q", bodyRestarted)
	}

	// 只删除运行目录和受托服务，保留源代码。
	depFinal, _ := st.GetDeployment(dep.ID)
	if _, err := eng.CleanupRemoteResources(ctx, depFinal, deployer.CleanupOptions{
		CleanupService: true,
		CleanupFiles:   true,
	}); err != nil {
		t.Fatalf("CleanupRemoteResources: %v", err)
	}
	if _, err := host.LocalServicesStore().GetLocalService(svc.ID); !errors.Is(err, localsvc.ErrNotFound) {
		t.Fatalf("本机服务未清理 %v", err)
	}
	after, err := st.GetDeployment(dep.ID)
	if err != nil || after.LocalServiceID != "" {
		t.Fatalf("本机关联未解除 %v", err)
	}
	if _, err := os.Stat(deployRoot); !os.IsNotExist(err) {
		t.Fatalf("expected deployRoot %s to be removed, stat err=%v", deployRoot, err)
	}
	if _, err := os.Stat(filepath.Join(srcDir, "main.go")); err != nil {
		t.Fatalf("source directory %s must never be deleted during deployment cleanup: %v", srcDir, err)
	}
}

// freeLocalPort 接收 t（测试对象），返回临时回环端口，监听失败时中止测试。
func freeLocalPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

// writeGoHTTPServerSource 接收 t（测试对象）、dir、version（目录与版本字符串）和 port（端口整数）。写入测试服务源码，无返回值，写入失败中止测试。
func writeGoHTTPServerSource(t *testing.T, dir, version string, port int) {
	t.Helper()
	goMod := "module localdemo\n\ngo 1.22\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	src := fmt.Sprintf(`package main

import (
	"fmt"
	"net/http"
	"os"
	"strings"
)

// main 无参数，在临时端口启动回环测试服务。监听失败时退出，由健康检查报告失败。
func main() {
 fmt.Println("local-demo-start")
	cfgBytes, _ := os.ReadFile("config.txt")
	mux := http.NewServeMux()
	// 处理健康请求并返回版本、环境和配置内容，响应失败由客户端断言检查。
 mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, "%s|%%s|%%s", os.Getenv("APP_GREETING"), strings.TrimSpace(string(cfgBytes)))
	})
	_ = http.ListenAndServe("127.0.0.1:%d", mux)
}
`, version, port)
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

// rel1Log 接收 rel（可空发布记录），返回发布日志或缺失提示，无错误。
func rel1Log(rel *deploymodel.Release) string {
	if rel == nil {
		return "<nil release>"
	}
	return rel.LogOutput
}

// mustHTTPGet 接收 t（测试对象）与 url（本机地址），返回响应正文。进程启动后可能尚未监听，最多等五秒，超时则中止测试。
func mustHTTPGet(t *testing.T, url string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return string(b)
			}
			lastErr = fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(b))
		} else {
			lastErr = err
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("GET %s failed: %v", url, lastErr)
	return ""
}

// TestLocalDeploymentAuthority 接收 t（测试对象），无返回值。身份、服务归属或功能停用未被拒绝时中止测试。
// 仅登记一条未启动的本机记录，任何失败路径都不能触发实际进程操作。
func TestLocalDeploymentAuthority(t *testing.T) {
	host := openHostStore(t)
	local, err := localsvc.NewWithStore(host.LocalServicesStore(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	svc, err := local.Store().CreateLocalService(localsvc.LocalService{Kind: localsvc.LocalKindProcess, ProjectID: "owner", Name: "受托测试", Spec: localsvc.LocalServiceSpec{Command: "true"}})
	if err != nil {
		t.Fatal(err)
	}
	enabled, allowed := true, true
	// 两个宿主策略回调分别按模块标识和当前执行配置返回许可，不访问外部服务。
	b := broker.New(func(id string) bool { return id != "local" || enabled }, func() bool { return allowed })
	local.RegisterCapabilities(b)
	ctx := context.Background()
	caller := broker.BuiltinCaller("deploy")
	// 设备认证仅接受由原生执行器创建的写入口。即便调用者有部署权限，序列化请求也不能取得口令。
	const sudoInput = "local.sudo_input.v1"
	if _, err := b.Call(ctx, caller, sudoInput, json.RawMessage(`{}`)); err == nil {
		t.Fatal("本机认证不能通过通用接口调用")
	}
	if _, err := b.CallLocal(ctx, caller, sudoInput, json.RawMessage(`{}`)); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatalf("原生认证应拒绝伪造的输入 %v", err)
	}
	if _, err := b.CallLocal(ctx, broker.BuiltinCaller("other"), sudoInput, nil); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatalf("未授权调用者应被拒绝 %v", err)
	}
	raw := json.RawMessage(fmt.Sprintf(`{"op":"remove","project_id":"owner","service_id":%q}`, svc.ID))
	if _, err := b.Call(ctx, caller, monitor.DeploymentProcessV1, raw); err == nil {
		t.Fatal("通用接口不应获得本机执行权")
	}
	forged := caller
	forged.Internal = false
	if _, err := b.CallLocal(ctx, forged, monitor.DeploymentProcessV1, raw); err == nil {
		t.Fatal("不得通过自报模块名取得执行权限")
	}
	if _, err := b.CallLocal(ctx, broker.BuiltinCaller("other"), monitor.DeploymentProcessV1, raw); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatalf("错误调用者 %v", err)
	}
	ctrl := monitor.NewProcessController(b, host.DeployRecords())
	dep := &deploymodel.Deployment{ID: "example", HostID: model.LocalHostID, ProjectID: "other", ProcessMode: "process", LocalServiceID: svc.ID}
	if err := ctrl.RemoveProcess(ctx, dep); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatalf("不应接管他人服务 %v", err)
	}
	dep.ProjectID = "owner"
	dep.HostID = "remote"
	if err := ctrl.ControlProcess(ctx, dep, "stop"); err == nil {
		t.Fatal("远端实例不应调用本机进程")
	}
	dep.HostID = model.LocalHostID
	enabled = false
	if err := ctrl.RemoveProcess(ctx, dep); err == nil {
		t.Fatal("模块停用仍允许删除")
	}
	enabled, allowed = true, false
	if err := ctrl.RemoveProcess(ctx, dep); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatalf("未拒绝受限宿主 %v", err)
	}
	if _, err := local.Store().GetLocalService(svc.ID); err != nil {
		t.Fatalf("拒绝请求后服务应保留 %v", err)
	}
}
