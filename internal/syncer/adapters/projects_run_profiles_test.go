// 宿主同步回归只经项目公开接口构造配置，不读取项目表或服务模块状态。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"dashbord/internal/store"
	modprojects "dashbord/modules/projects"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/syncer"
)

// TestProjectsRunProfilesRoundTrip 接收 t（两端同步上下文），无返回值。核对并发修改与移除、无回环及两种恢复路径。
func TestProjectsRunProfilesRoundTrip(t *testing.T) {
	testProjectsDefinitionRoundTrip(t, "run_profile")
}

// TestProjectsWorkflowRoundTrip 接收 t（双设备同步上下文），无返回值。检查工作流与运行配置独立导出，恢复定义不触发执行。
func TestProjectsWorkflowRoundTrip(t *testing.T) {
	testProjectsDefinitionRoundTrip(t, "workflow")
}

// testProjectsDefinitionRoundTrip 接收 t（测试上下文）与 kind（独立协议类型），无返回值。复用同一组离线分支及恢复场景。
func testProjectsDefinitionRoundTrip(t *testing.T, kind string) {
	t.Helper()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true}
	a := newProjectsTestDevice(t, be, "A", mods)
	b := newProjectsTestDevice(t, be, "B", mods)
	root := t.TempDir()
	p, err := a.st.ProjectsStore().CreateProject(modprojects.Project{Name: "跨端任务", LocalDir: root})
	if err != nil {
		t.Fatal(err)
	}
	id := "90a4b99a-f348-4178-a587-ea91b28fa48f"
	// syncAll 接收 devices（同步顺序），无返回值。任一端报告传输或应用失败时终止。
	syncAll := func(devices ...*testDevice) {
		t.Helper()
		for _, d := range devices {
			report, err := d.eng.RunSync(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if report.Error != "" {
				t.Fatal(report.Error)
			}
		}
	}
	// request 接收 d（目标设备）、method 与 path（公开路由）、body（输入）、out（回执），无返回值，失败终止。
	request := func(d *testDevice, method, path string, body, out any) {
		t.Helper()
		router := chi.NewRouter()
		modprojects.NewWithStore(d.st.ProjectsStore()).Mount(router)
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, "/projects-hub/"+p.ID+"/"+path, bytes.NewReader(raw)))
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), out) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	// save 接收 d（目标端）、parents（已确认版本）和 name（空值表示移除），返回新标识。任何失配终止。
	save := func(d *testDevice, parents []string, name string) string {
		var definition any
		if name != "" {
			definition = map[string]any{"name": name, "kind": "task", "program": "go", "args": []string{"version"}, "dir": ".", "timeout": 15, "env": []string{"LOCAL_TOKEN"}, "refs": map[string]string{"LOCAL_TOKEN": "LOCAL_SOURCE"}, "success": []int{0}}
		}
		var result struct{ Version string }
		if kind == "workflow" {
			const serviceID = "322ef4e2-f668-48fd-800d-456f76e49911"
			// 配置版本与工作流版本独立。只在起始设备建立一次引用，其他设备只能通过同步和恢复取得定义。
			if len(parents) == 0 {
				var saved struct{ Version string }
				request(d, "PUT", "run-profiles", map[string]any{"id": id, "definition": definition}, &saved)
				if saved.Version == "" {
					t.Fatal("运行配置未保存")
				}
				request(d, "PUT", "run-profiles", map[string]any{"id": serviceID, "definition": map[string]any{"name": "测试服务", "kind": "service", "program": "example-server", "dir": ".", "port": 34001}}, &saved)
			}
			var flow any
			if name != "" {
				flow = map[string]any{"name": name, "parallel": 2, "failure": "continue", "steps": []any{map[string]any{"key": "启动", "profile": serviceID, "ready_seconds": 15, "cleanup": true}, map[string]any{"key": "检查", "needs": []string{"启动"}, "profile": id, "outputs": []string{"result.txt"}}}}
			}
			request(d, "PUT", "workflows", map[string]any{"id": "bd83862e-f234-4545-b62c-8b5206c92c98", "parents": parents, "flow": flow, "remove": name == ""}, &result)
		} else {
			request(d, "PUT", "run-profiles", map[string]any{"id": id, "parents": parents, "definition": definition, "remove": name == ""}, &result)
		}
		if result.Version == "" {
			t.Fatal("没有收到版本")
		}
		return result.Version
	}
	// check 接收 d（待核对设备）、heads（预期版本）和 n（总版本数），返回可供恢复的项目快照。泄漏或投影异常时失败。
	check := func(d *testDevice, heads []string, n int) []syncer.ChangeRecord {
		t.Helper()
		var state struct {
			Profiles []struct{ Heads []string }
			Items    []struct{ Heads []string }
			Runs     []json.RawMessage
		}
		if kind == "workflow" {
			request(d, "GET", "workflows", nil, &state)
			state.Profiles = state.Items
		} else {
			request(d, "GET", "scripts?view=editor", nil, &state)
		}
		if len(state.Runs) != 0 || len(state.Profiles) != 1 || !slices.Equal(state.Profiles[0].Heads, heads) {
			t.Fatal("配置分支错误或发生自动执行", state)
		}
		ad := modprojects.NewProjectsAdapter(d.st.ProjectsStore())
		rows, err := ad.ExportAll(t.Context(), syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		policies := 0
		for _, row := range rows {
			if row.EntityType != kind {
				continue
			}
			one, err := ad.ExportEntity(t.Context(), kind, row.EntityID, syncer.ExportOpts{})
			if err != nil || one == nil || one.Hash != row.Hash || !bytes.Equal(one.Payload, row.Payload) {
				t.Fatal("单条与全量导出不一致", err)
			}
			for _, forbidden := range []string{root, "should-not-sync", "needs_outbox", "executable", "permit", "attempts", "pid", "token", "checkpoint", "lease", "instance", "private-lease", "enc:v1:", "private-device-entry"} {
				if strings.Contains(string(row.Payload), forbidden) {
					t.Fatal("泄漏本机状态")
				}
			}
			// 便携引用名参与版本标识，实际值和本机密文不得出现在两种恢复输入中。
			if kind == "run_profile" && !bytes.Contains(row.Payload, []byte(`"definition":null`)) && !bytes.Contains(row.Payload, []byte(`"LOCAL_TOKEN":"LOCAL_SOURCE"`)) {
				t.Fatal("缺少变量引用关系")
			}
			if kind == "workflow" {
				var revision struct {
					Flow *struct {
						Steps []struct {
							Ready   int  `json:"ready_seconds"`
							Cleanup bool `json:"cleanup"`
						} `json:"steps"`
					} `json:"workflow"`
				}
				if err := json.Unmarshal(row.Payload, &revision); err != nil {
					t.Fatal(err)
				}
				if revision.Flow != nil {
					steps := revision.Flow.Steps
					if len(steps) != 2 || steps[0].Ready != 15 || !steps[0].Cleanup {
						t.Fatal("服务步骤策略未保留")
					}
					policies++
				}
			}
			count++
		}
		if kind == "workflow" && policies == 0 {
			t.Fatal("未导出服务步骤")
		}
		if count != n {
			t.Fatal(count, n)
		}
		return rows
	}
	t.Setenv("LOCAL_TOKEN", "should-not-sync")
	first := save(a, nil, "检查")
	if kind == "run_profile" {
		// 从公开入口显式保存设备值，其他设备及恢复目标只能取得引用定义。
		var view struct{ Base string }
		body := map[string]any{"id": id, "version": first}
		request(a, "POST", "run-profiles/inputs", body, &view)
		body["base"] = view.Base
		body["device"] = map[string]string{"LOCAL_TOKEN": "private-device-entry"}
		request(a, "POST", "run-profiles/inputs", body, &view)
	}
	syncAll(a, b)
	check(b, []string{first}, 1)
	left := save(a, []string{first}, "本机修订")
	right := save(b, []string{first}, "")
	branches := []string{left, right}
	slices.Sort(branches)
	syncAll(a, b, a, b)
	check(a, branches, 3)
	check(b, branches, 3)
	merged := save(b, branches, "合并")
	syncAll(b, a, b)
	records := check(a, []string{merged}, 4)
	be.ResetStats()
	syncAll(a, b)
	if be.UploadedBytes != 0 {
		t.Fatal("收敛后发生上传", be.UploadedBytes)
	}
	c := newProjectsTestDevice(t, be, "C", mods)
	if _, err := modprojects.NewProjectsAdapter(c.st.ProjectsStore()).RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	check(c, []string{merged}, 4)
	backup, err := a.eng.CreateDeviceBackup(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	d := newProjectsTestDevice(t, be, "D", mods)
	if _, err := d.eng.RestoreDeviceBackup(t.Context(), backup["key"].(string), []string{store.SyncModProjects}); err != nil {
		t.Fatal(err)
	}
	check(d, []string{merged}, 4)
}
