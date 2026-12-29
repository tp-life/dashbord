package localmodels

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/events"

	"dashbord/internal/store"
)

// TestMain 接收测试控制器 m，按参数选择测试进程或独立语音服务，无返回值，异常以进程退出码报告。
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "local-tts-worker" {
		if mode := os.Getenv("DASHBORD_TEST_WORKER"); mode != "" {
			runFixtureWorker(mode)
			return
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := RunWorker(ctx, os.Args[2:]); err != nil {
			_, _ = os.Stderr.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// openTestStore 使用测试句柄 t 创建独立加密数据库，返回存储实例，初始化失败终止测试。
func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cip)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// makeFakeWheelBytes 以测试句柄 t、库文件名字符串和文件字典构造模拟安装包，返回压缩字节及摘要，编码失败终止测试。
func makeFakeWheelBytes(t *testing.T, libName string, files map[string]string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if files == nil {
		files = map[string]string{
			"neutts/" + libName:             "fake-shared-lib",
			"neutts/neutts-data/zh_g2p.bin": "fake-g2p-data",
			"neutts/voices/voices.json":     `{"mei":{"language":"zh","transcript":"测试"}}`,
			"neutts/voices/mei.mtv":         "fake-voice",
		}
	}
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	raw := buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])
}

// TestExtractWheelRejectsZipSlip 验证压缩包路径隔离。参数 t 为测试句柄，无返回值，断言失败时报告测试错误。
func TestExtractWheelRejectsZipSlip(t *testing.T) {
	plat := CheckPlatform()
	libName := plat.LibName
	if libName == "" {
		libName = "libneutts.so"
	}
	raw, _ := makeFakeWheelBytes(t, libName, map[string]string{
		"neutts/voices/../../evil.txt": "pwn",
		"neutts/voices/voices.json":    "{}",
		"neutts/neutts-data/data.bin":  "ok",
		"neutts/" + libName:            "ok",
	})
	whl := filepath.Join(t.TempDir(), "bad.whl")
	if err := os.WriteFile(whl, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	err := extractWheelRuntime(whl, filepath.Join(t.TempDir(), "rt"), libName)
	if err == nil || !strings.Contains(err.Error(), "非法路径") {
		t.Fatalf("非法文件未触发路径检查：%v", err)
	}
}

// TestDownloadInstallCheckUpdateAndUninstallLifecycle 验证下载、升级回退、切换和卸载。参数 t 为测试句柄，无返回值，断言失败时报告测试错误。
func TestDownloadInstallCheckUpdateAndUninstallLifecycle(t *testing.T) {
	plat := CheckPlatform()
	if !plat.Supported {
		t.Skip("platform unsupported: " + plat.Reason)
	}

	whl201, sha201 := makeFakeWheelBytes(t, plat.LibName, nil)
	whl202, sha202 := makeFakeWheelBytes(t, plat.LibName, nil)

	// 模拟固定版和新版运行库源，确保更新测试无需联网。
	var pypiSrv *httptest.Server
	pypiSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/neutts/2.0.1/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"info": map[string]string{"version": "2.0.1"},
				"urls": []map[string]any{{
					"filename": "neutts-2.0.1-py3-none-" + plat.WheelTag + ".whl",
					"url":      pypiSrv.URL + "/files/2.0.1.whl",
					"size":     len(whl201),
					"digests":  map[string]string{"sha256": sha201},
				}},
			})
		case "/neutts/json", "/neutts/2.0.2/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"info": map[string]string{"version": "2.0.2"},
				"urls": []map[string]any{{
					"filename": "neutts-2.0.2-py3-none-" + plat.WheelTag + ".whl",
					"url":      pypiSrv.URL + "/files/2.0.2.whl",
					"size":     len(whl202),
					"digests":  map[string]string{"sha256": sha202},
				}},
			})
		case "/files/2.0.1.whl":
			_, _ = w.Write(whl201)
		case "/files/2.0.2.whl":
			_, _ = w.Write(whl202)
		default:
			http.NotFound(w, r)
		}
	}))
	defer pypiSrv.Close()

	// 模拟需要只读令牌的模型仓库。
	const oldRev = "2222222222222222222222222222222222222222"
	const newRev = "1111111111111111111111111111111111111111"
	hfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/models/"+DefaultHFRepo {
			_ = json.NewEncoder(w).Encode(map[string]string{"sha": newRev})
			return
		}
		if r.Header.Get("Authorization") != "Bearer hf_test_token" {
			http.Error(w, "gated repo", http.StatusForbidden)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/SHA256SUMS"):
			fmt.Fprintf(w, "%x  %s\n%x  %s\n", sha256.Sum256([]byte("fake-backbone-gguf-content")), backboneFile, sha256.Sum256([]byte("fake-decoder-gguf-content")), decoderFile)
		case strings.HasSuffix(r.URL.Path, "/config.json"):
			_, _ = w.Write([]byte(`{"name":"NeuTTS Mini 1","sample_rate":24000}`))
		case strings.HasSuffix(r.URL.Path, "/"+backboneFile):
			_, _ = w.Write([]byte("fake-backbone-gguf-content"))
		case strings.HasSuffix(r.URL.Path, "/"+decoderFile):
			_, _ = w.Write([]byte("fake-decoder-gguf-content"))
		case strings.HasSuffix(r.URL.Path, "/"+licenseFile):
			_, _ = w.Write([]byte("NeuTTS Open License 1.1"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer hfSrv.Close()

	t.Setenv("DASHBORD_NEUTTS_PYPI_BASE", pypiSrv.URL)
	t.Setenv("HF_ENDPOINT", hfSrv.URL)
	// 隔离开发机上的真实凭据，未授权场景必须只依赖模拟源的响应。
	t.Setenv("HF_TOKEN", "")
	t.Setenv("HUGGING_FACE_HUB_TOKEN", "")
	t.Setenv("HF_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())

	st := openTestStore(t)
	dataDir := t.TempDir()
	mgr := NewManager(st, dataDir, events.New())
	ctx := context.Background()
	hc := &http.Client{Timeout: 10 * time.Second}

	// 无令牌时需明确提示授权步骤。
	_, err := installWeightsOnline(ctx, hc, mgr.modelDir(), DefaultHFRepo, DefaultModelRevision, "", "2.0.1", func(_, _ string, _ int, _, _ int64) {})
	if err == nil || !strings.Contains(err.Error(), "Hugging Face") {
		t.Fatalf("expected Hugging Face auth error without token, got: %v", err)
	}

	// 验证持有令牌时的下载、摘要校验与清单写入。
	rtVer, err := installRuntimeFromPyPI(ctx, hc, mgr.runtimesRoot(), "2.0.1", plat, func(_, _ string, _ int, _, _ int64) {})
	if err != nil || rtVer != "2.0.1" {
		t.Fatalf("installRuntimeFromPyPI: ver=%q err=%v", rtVer, err)
	}
	man, err := installWeightsOnline(ctx, hc, mgr.modelDir(), DefaultHFRepo, oldRev, "hf_test_token", rtVer, func(_, _ string, _ int, _, _ int64) {})
	if err != nil {
		t.Fatalf("installWeightsOnline: %v", err)
	}
	if man.Revision != oldRev || len(man.FilesSHA256) < 3 {
		t.Fatalf("unexpected manifest: %+v", man)
	}

	// 仅变更本机配置且音色保持不变，发件箱不应增加记录。
	_, err = mgr.UpdateConfig(ModelConfig{Enabled: true, Voice: "mei", IdleUnloadMinutes: 5, AutoStart: true, ActiveRuntime: "2.0.1", ModelRevision: DefaultModelRevision})
	if err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	var outboxCount int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM sync_outbox`).Scan(&outboxCount); err != nil {
		t.Fatalf("query sync_outbox: %v", err)
	}
	if outboxCount != 0 {
		t.Fatalf("expected 0 sync_outbox rows for machine-local settings, got %d", outboxCount)
	}

	// 分别检查运行库版本与模型提交是否有更新。
	upd, err := mgr.CheckUpdate(ctx)
	if err != nil {
		t.Fatalf("CheckUpdate: %v", err)
	}
	if !upd.HasRuntimeUpdate || upd.LatestRuntime != "2.0.2" {
		t.Fatalf("expected runtime update to 2.0.2, got %+v", upd)
	}
	if !upd.HasModelUpdate || upd.LatestModelRevision != newRev {
		t.Fatalf("expected model update to %s, got %+v", newRev, upd)
	}

	// 模拟候选版本试读失败后恢复旧版，后续成功时才清理旧文件。
	updRT, updModel := true, true
	t.Setenv("DASHBORD_TEST_WORKER", "invalid")
	if err := mgr.StartUpdate(UpdateRequest{HFToken: "hf_test_token", UpdateRuntime: &updRT, UpdateModel: &updModel}); err != nil {
		t.Fatal(err)
	}
	before := waitTask(t, mgr, "error")
	if !strings.Contains(before.Task.Error, "试读失败") || before.RuntimeVersion != "2.0.1" || before.ModelRevision != oldRev || !runtimeDirValid(before.RuntimeDir, plat.LibName) {
		t.Fatalf("试读失败未保留旧版：%+v", before)
	}
	t.Setenv("DASHBORD_TEST_WORKER", "valid")
	// 自检通过后模拟数据库提交失败，只有配置成功落盘后才允许删除旧版。
	mgr.st = failedSettings{st}
	if err := mgr.StartUpdate(UpdateRequest{HFToken: "hf_test_token"}); err != nil {
		t.Fatal(err)
	}
	failed := waitTask(t, mgr, "error")
	if !strings.Contains(failed.Task.Error, "模拟提交失败") || failed.RuntimeVersion != "2.0.1" || !runtimeDirValid(before.RuntimeDir, plat.LibName) {
		t.Fatalf("配置提交失败意外切换版本：%+v", failed)
	}
	mgr.st = st
	if err := mgr.StartUpdate(UpdateRequest{HFToken: "hf_test_token", UpdateRuntime: &updRT, UpdateModel: &updModel}); err != nil {
		t.Fatalf("StartUpdate: %v", err)
	}
	s := waitTask(t, mgr, "done")
	if s.State != "stopped" {
		t.Fatal("更新后应保持停止状态")
	}
	if s.RuntimeVersion != "2.0.2" || s.ModelRevision != newRev {
		t.Fatalf("post-update status mismatch: rt=%s rev=%s", s.RuntimeVersion, s.ModelRevision)
	}
	if _, err := os.Stat(before.RuntimeDir); !os.IsNotExist(err) {
		t.Errorf("expected superseded runtime 2.0.1 to be cleaned up")
	}

	// 卸载删除本机文件并禁用模型。
	if err := mgr.Uninstall(); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	s = mgr.Status()
	if s.Installed || s.Config.Enabled {
		t.Fatalf("expected uninstalled & disabled, got installed=%v enabled=%v", s.Installed, s.Config.Enabled)
	}
}

// TestManagedWorkerLiveEndToEnd 验证离线导入、独立进程和真实朗读。参数 t 为测试句柄，无返回值，断言失败时报告测试错误。
func TestManagedWorkerLiveEndToEnd(t *testing.T) {
	libDir := os.Getenv("DASHBORD_NEUTTS_TEST_RUNTIME")
	modelCache := detectLocalHFCache()
	plat := CheckPlatform()
	if !plat.Supported || modelCache == "" || !runtimeDirValid(libDir, plat.LibName) {
		t.Skip("live local NeuTTS assets not present on this host")
	}

	// 重新执行测试二进制，覆盖实际进程握手和回环通信。
	selfBin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	st := openTestStore(t)
	dataDir := t.TempDir()
	mod := New(st, dataDir, events.New())
	mgr := mod.Manager()
	mgr.ExecutableOverride = selfBin
	t.Cleanup(func() { _ = mod.Close() })

	// 从临时指定的运行库与缓存导入，不修改源文件。
	if err := mgr.StartImport(ImportRequest{ModelDir: modelCache, RuntimePath: libDir}); err != nil {
		t.Fatalf("StartImport: %v", err)
	}
	s := waitTask(t, mgr, "done")
	if !s.Installed || s.State != "running" || s.PID == 0 {
		t.Fatalf("expected running worker after import, got state=%s installed=%v pid=%d err=%s", s.State, s.Installed, s.PID, s.LastError)
	}
	t.Logf("managed worker running: pid=%d rss=%d bytes compute=%s", s.PID, s.MemoryBytes, s.Compute)

	// 通过宿主同款路由验证请求解析和响应。
	r := chi.NewRouter()
	mod.Mount(r)

	// 高密度数字朗读可能超过时限，验证递归拆分和音频拼接。
	longText := strings.Repeat("订单编号为123456789，预计在2026年12月29日上午10点30分送达，", 3) + "请留意查收。"
	for _, tc := range []struct {
		name  string
		text  string
		voice string
	}{
		{"zh_short", "傍晚，雨终于停了。她把书翻到折角的那一页。", "mei"},
		{"zh_long_numeric", longText, "wei"},
		{"en_short", "Reading books locally on your Mac is fast and private.", "amelia"},
	} {
		body, _ := json.Marshal(map[string]string{"text": tc.text, "voice": tc.voice, "priority": "high"})
		req := httptest.NewRequest(http.MethodPost, "/local-models/tts/speech", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		t0 := time.Now()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d: %s", tc.name, rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != "audio/wav" {
			t.Fatalf("%s: content-type=%q, want audio/wav", tc.name, ct)
		}
		wav := rec.Body.Bytes()
		if len(wav) < 10000 || !bytes.Equal(wav[:4], []byte("RIFF")) {
			t.Fatalf("%s: invalid wav len=%d", tc.name, len(wav))
		}
		t.Logf("%s: %d bytes WAV in %v", tc.name, len(wav), time.Since(t0).Round(time.Millisecond))
	}

	// 重复请求应复用内存缓存。
	body, _ := json.Marshal(map[string]string{"text": "傍晚，雨终于停了。她把书翻到折角的那一页。", "voice": "mei"})
	req := httptest.NewRequest(http.MethodPost, "/local-models/tts/speech", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	t0 := time.Now()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || time.Since(t0) > 50*time.Millisecond {
		t.Fatalf("expected fast cache hit, got code=%d dur=%v", rec.Code, time.Since(t0))
	}

	// 停止后验证子进程已释放。
	if err := mgr.StopWorker(); err != nil {
		t.Fatalf("StopWorker: %v", err)
	}
	if after := mgr.Status(); after.State != "stopped" || after.PID != 0 {
		t.Fatalf("expected stopped worker, got state=%s pid=%d", after.State, after.PID)
	}
}
