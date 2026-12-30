// 运行配置的本机确认与执行用例。只使用临时目录，托管服务始终由外部所有者决定是否启动。
package projects

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/modules/projects/domain/script"
	"github.com/go-chi/chi/v5"
)

// TestRunProfileConsent 接收 t（测试上下文），无返回值。模拟同一设备的预览、变更、执行、重放和移除恢复。
func TestRunProfileConsent(t *testing.T) {
	_, st := openTestProjectsStore(t)
	dir := t.TempDir()
	p, err := st.CreateProject(Project{Name: "短任务", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	router := chi.NewRouter()
	m.Mount(router)
	v := script.Revision{ProjectID: p.ID, ProfileID: "0bb6fbb4-d2f4-4d23-9009-300c64785053", Definition: &script.Profile{
		Name: "验证退出码", Kind: "task", Program: "sh", Args: []string{"-c", "echo PASS; exit 3"}, Dir: ".", Timeout: 4, Success: []int{3}, Pattern: "^PASS$",
	}}
	if err := st.saveRunProfile(v); err != nil {
		t.Fatal(err)
	}
	// launch 接收 token（可空票据）与 want（状态码），返回设备响应，状态或反序列化异常时终止用例。
	launch := func(token string, want int) struct {
		Preview profilePreview
		Run     RunInfo
		Service *Script
	} {
		t.Helper()
		raw, err := json.Marshal(map[string]string{"id": v.ProfileID, "version": v.ID(), "token": token})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", "/projects-hub/"+p.ID+"/run-profiles/launch", bytes.NewReader(raw)))
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
		var out struct {
			Preview profilePreview
			Run     RunInfo
			Service *Script
		}
		if want == 200 && json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal(w.Body.String())
		}
		return out
	}
	token := launch("", 200).Preview.Token
	if token == "" || len(m.projectRuns(p.ID)) != 0 {
		t.Fatal("预览不应启动任务")
	}
	// 宿主重启后即使项目和程序仍相同，也不能在另一个进程的空票据簿中找回批准。
	_, permit, _, err := m.resolveProfile(t.Context(), p, v.ProfileID, v.ID(), profileRuntime{}, false)
	if err != nil {
		t.Fatal(err)
	}
	var restarted profilePermits
	if _, err := restarted.authorize(token, permit); err == nil {
		t.Fatal("重启后沿用旧批准")
	}
	// 暂时移走目录使确认在读取阶段失败。还原同一物理目录后重放原请求仍须拒绝，且不创建任何进程。
	moved := filepath.Join(t.TempDir(), "away")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	launch(token, 409)
	if err := os.Rename(moved, dir); err != nil {
		t.Fatal(err)
	}
	launch(token, 409)
	token = launch("", 200).Preview.Token
	result := launch(token, 200)
	launch(token, 409)
	m.runs.mu.Lock()
	run := m.runs.byID[result.Run.ID]
	m.runs.mu.Unlock()
	if run == nil {
		t.Fatal("无运行回执")
	}
	select {
	case <-run.done:
	case <-time.After(8 * time.Second):
		t.Fatal("任务未按时退出")
	}
	info := run.snapshot()
	if info.Status != "success" || info.ExitCode != 3 || info.Matches == nil || *info.Matches != 1 {
		t.Fatal(info)
	}
	stale := launch("", 200).Preview.Token
	removed := v
	removed.Parents = []string{v.ID()}
	removed.Definition = nil
	if err := st.saveRunProfile(removed); err != nil {
		t.Fatal(err)
	}
	launch(stale, 409)
	if err := st.saveRunProfile(v); err == nil {
		t.Fatal("旧版本覆盖了移除决定")
	}
	v.Parents = []string{removed.ID()}
	v.Definition = &script.Profile{Name: "常驻", Kind: "service", Program: "sh", Args: []string{"-c", "echo 'owned' > marker"}, Dir: "."}
	if err := st.saveRunProfile(v); err != nil {
		t.Fatal(err)
	}
	service := launch(launch("", 200).Preview.Token, 200).Service
	if service == nil || !strings.Contains(service.Command, "owned") || len(m.projectRuns(p.ID)) != 1 {
		t.Fatal("交接意外变成项目进程")
	}
	if _, err := os.Stat(filepath.Join(dir, "marker")); !os.IsNotExist(err) {
		t.Fatal("常驻服务未经托管即执行")
	}
}

// TestRunProfileEnvironment 接收 t（测试上下文），无返回值。检查未声明变量隔离、空值覆盖及缺失变量拒绝。
func TestRunProfileEnvironment(t *testing.T) {
	t.Setenv("DEMO_TOKEN", "system")
	t.Setenv("UNUSED_SECRET", "must-stay-local")
	p := &Project{DefaultEnvVars: []EnvVar{{Key: "DEMO_TOKEN", Value: ""}}}
	env, sources, err := resolveProfileVariables(p, script.Profile{Env: []string{"DEMO_TOKEN"}}, profileLocalValues{}, nil, 0, true)
	if err != nil || len(sources) != 1 || sources[0].Source != "项目" || !strings.Contains(strings.Join(env, "\n")+"\n", "DEMO_TOKEN=\n") || strings.Contains(strings.Join(env, "\n"), "UNUSED_SECRET") {
		t.Fatal("变量来源或隔离错误")
	}
	if _, _, err := resolveProfileVariables(p, script.Profile{Env: []string{"DASHBORD_MISSING_TEST_KEY_29"}}, profileLocalValues{}, nil, 0, true); err == nil {
		t.Fatal("缺少引用时没有阻止启动")
	}
}
