// 本文件使用测试子进程复现候选试读失败、禁用、空闲回收和启动取消，无需网络或真实模型。
package localmodels

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// runFixtureWorker 由测试二进制子进程调用。mode 为测试行为，阻塞至父进程结束，无返回值，启动错误由父进程检测。
// 使用真实回环端口与父进程握手，从而覆盖在途启动和试读错误，避免在生产代码留跳过自检的分支。
func runFixtureWorker(mode string) {
	if mode == "slow" {
		time.Sleep(15 * time.Second)
	}
	// 子进程从启动参数解析候选运行库版本，模拟真实健康检查对已加载版本的报告。
	version := ""
	for i, arg := range os.Args {
		if arg == "--lib" && i+1 < len(os.Args) {
			version = filepath.Base(filepath.Dir(os.Args[i+1]))
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			fmt.Fprintf(w, `{"status":"ok","compute":"cpu","version":%q}`, version)
			return
		}
		if mode == "crash" {
			os.Exit(17)
		}
		if mode == "invalid" {
			fmt.Fprint(w, "invalid")
			return
		}
		_, _ = w.Write(encodeFloat32ToWAV([]float32{0, .1, -.1}, SampleRate))
	}))
	defer server.Close()
	fmt.Println("READY", strings.TrimPrefix(server.URL, "http://"))
	select {}
}

// waitTask 等待 m 的任务结束，t 为测试句柄，stage 为预期终态。返回最终状态，超时或状态不符时中止测试。
func waitTask(t *testing.T, m *Manager, stage string) ModelStatus {
	t.Helper()
	m.mu.Lock()
	done := m.taskDone
	m.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(45 * time.Second):
			t.Fatal("后台任务超时")
		}
	}
	s := m.Status()
	if s.Task == nil || s.Task.Active || s.Task.Stage != stage {
		t.Fatalf("需要 %s，实际 %+v", stage, s.Task)
	}
	return s
}

// TestStartStopAndAuthorization 用隔离测试句柄 t 验证进程代号、授权及空闲释放，无返回值，任一不变量破坏即失败。
func TestStartStopAndAuthorization(t *testing.T) {
	m := NewManager(nil, t.TempDir(), nil)
	if !m.platform.Supported {
		t.Skip(m.platform.Reason)
	}
	defer m.Close()
	rt := filepath.Join(m.runtimesRoot(), DefaultRuntimeVersion)
	data := m.modelDir()
	for _, dir := range []string{data, filepath.Join(rt, "neutts-data"), filepath.Join(rt, "voices")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{filepath.Join(rt, m.platform.LibName), filepath.Join(rt, "voices", "voices.json"), filepath.Join(data, backboneFile), filepath.Join(data, decoderFile), filepath.Join(data, configFile)} {
		if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	cfg := defaultModelConfig()
	cfg.Enabled = true
	if _, err := m.UpdateConfig(cfg); err != nil {
		t.Fatal(err)
	}
	// 连续启动失败时应阻止第四次拉起。人为推进上一次失败时间以验证冷却到期恢复，不依赖实际等待。
	m.ExecutableOverride = filepath.Join(t.TempDir(), "missing")
	for i := 0; i < 3; i++ {
		if err := m.EnsureRunning(ctx); err == nil || strings.Contains(err.Error(), "连续异常") {
			t.Fatalf("第 %d 次启动返回异常：%v", i+1, err)
		}
	}
	m.ExecutableOverride = ""
	if err := m.EnsureRunning(ctx); err == nil || !strings.Contains(err.Error(), "连续异常") {
		t.Fatalf("未触发连续失败保护：%v", err)
	}
	m.mu.Lock()
	m.lastCrashAt = time.Now().Add(-time.Minute)
	m.mu.Unlock()
	t.Setenv("DASHBORD_TEST_WORKER", "slow")
	result := make(chan error, 1)
	go func() { result <- m.EnsureRunning(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for m.Status().State != "starting" {
		if time.Now().After(deadline) {
			t.Fatal("未进入启动阶段")
		}
		time.Sleep(time.Millisecond)
	}
	if err := m.StopWorker(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err == nil || m.Status().State != "stopped" {
		t.Fatal("停止后进程重新启动")
	}
	// 首个子进程在收到正文后异常退出。切换测试环境只影响下一次启动，恢复过程必须由朗读请求自行完成。
	t.Setenv("DASHBORD_TEST_WORKER", "crash")
	if err := m.EnsureRunning(ctx); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DASHBORD_TEST_WORKER", "valid")
	if _, err := m.Speak(ctx, "测试", "", "high"); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.lastUsedAt = time.Now().Add(-time.Hour)
	m.speaking++
	m.mu.Unlock()
	m.checkIdleUnload()
	if m.Status().State != "running" {
		t.Fatal("活跃请求遭空闲回收")
	}
	m.mu.Lock()
	m.speaking--
	m.mu.Unlock()
	m.checkIdleUnload()
	if m.Status().State != "stopped" {
		t.Fatal("空闲进程未释放")
	}
	m.CanInstallCheck = func() (bool, string) { return false, "服务器禁用" }
	if _, err := m.Speak(ctx, "测试", "", "preview"); err == nil {
		t.Fatal("权限检查必须先于缓存")
	}
	if err := m.EnsureRunning(ctx); err == nil {
		t.Fatal("服务器不允许启动")
	}
	m.CanInstallCheck = nil
	cfg.Enabled = false
	if _, err := m.UpdateConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Speak(ctx, "测试", "", "high"); err == nil || m.TTSStatus().Ready {
		t.Fatal("禁用后不可提供音频")
	}
	if _, err := m.Speak(ctx, "新句子", "", "preview"); err == nil || m.Status().State != "stopped" {
		t.Fatal("禁用后不允许试听启动")
	}
}

// TestWeightIntegrity 使用测试句柄 t 验证权重缺失、被替换、版本比较边界，无返回值，错误接受不可信版本时失败。
func TestWeightIntegrity(t *testing.T) {
	got := pinnedHashes()
	got[decoderFile] = strings.Repeat("0", 64)
	if verifyWeights(got, pinnedHashes()) == nil {
		t.Fatal("不得接受被替换的权重")
	}
	if verifyWeights(pinnedHashes(), nil) == nil {
		t.Fatal("不得接受空校验清单")
	}
	if newerRuntime("2.0.1", "2.0.10") || !newerRuntime("2.0.10", "2.0.9") || newerRuntime("../bad", "2.0.1") {
		t.Fatal("运行库版本比较失败")
	}
}

// failedSettings 复用真实配置读取，仅在发布版本的最后一步模拟写入失败。
type failedSettings struct{ modelSettings }

// SaveLocalModelSettings 接收本机配置 local 和可选字符串音色 voice，始终返回模拟错误，不写入数据。
func (failedSettings) SaveLocalModelSettings(local any, voice string) error {
	return fmt.Errorf("模拟提交失败")
}
