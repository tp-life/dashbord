// 通过宿主装配的项目偏好接口模拟独立设备。显示设置不需要项目内容、外部模块、凭据或本机工作树。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"

	"dashbord/internal/store"
	"github.com/tp-life/workbench/syncer"
)

// display 接收 t（测试上下文）和 patch（本次需要修改的设置，空表示只读），返回实际读取或保存的配置。失败时终止用例。
func (d *listViewDevice) display(t *testing.T, patch map[string]string) map[string]string {
	t.Helper()
	const path = "/projects-hub/display-options"
	var state struct {
		Values    map[string]string
		Revisions map[string]string
	}
	w := httptest.NewRecorder()
	d.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &state) != nil || state.Values == nil {
		t.Fatalf("读取显示设置失败 %s", w.Body.String())
	}
	if patch == nil {
		return state.Values
	}
	maps.Copy(state.Values, patch)
	body, err := json.Marshal(map[string]any{"expected": state.Revisions, "values": state.Values})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	d.router.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("保存显示设置失败 %s", w.Body.String())
	}
	return d.display(t, nil)
}

// TestProjectDisplayPreferences 接收 t（测试上下文），无返回值。离线合并丢项、同项不收敛、墓碑串扰、回环与整机恢复偏差均导致失败。
func TestProjectDisplayPreferences(t *testing.T) {
	be := syncer.NewMemoryBackend()
	a, b := newViewDevice(t, be, "A", false), newViewDevice(t, be, "B", false)
	a.display(t, map[string]string{"preset": "light"})
	b.display(t, map[string]string{"deploy": "show", "branches": "hide"})
	// 身份相同但类型不同的偏好不能覆盖彼此，隐藏入口时原快捷键选择仍需保留。
	b.shortcuts(t, map[string]string{"branches": "x"})
	syncViewDevices(t, a, b, a, b)
	for _, d := range []*listViewDevice{a, b} {
		values := d.display(t, nil)
		if values["preset"] != "light" || values["deploy"] != "show" || values["branches"] != "hide" || d.shortcuts(t, nil)["branches"] != "x" {
			t.Fatalf("离线合并错误 %v", values)
		}
	}
	a.display(t, map[string]string{"preset": "standard"})
	b.display(t, map[string]string{"preset": "full", "deploy": "inherit"})
	syncViewDevices(t, b, a, b, a)
	merged := a.display(t, nil)
	if !maps.Equal(merged, b.display(t, nil)) || merged["preset"] != "full" && merged["preset"] != "standard" || merged["deploy"] != "inherit" || merged["branches"] != "hide" {
		t.Fatalf("同一预设冲突或删除覆盖未收敛 %v", merged)
	}
	be.ResetStats()
	syncViewDevices(t, a, b)
	if be.UploadedBytes != 0 {
		t.Fatalf("收敛后仍上传 %d 字节", be.UploadedBytes)
	}
	backup, err := a.engine.CreateDeviceBackup(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	c := newViewDevice(t, be, "C", false)
	if _, err = c.engine.RestoreDeviceBackup(t.Context(), backup["key"].(string), []string{store.SyncModPreferences}); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(merged, c.display(t, nil)) || c.shortcuts(t, nil)["branches"] != "x" {
		t.Fatal("整机恢复丢失预设、覆盖或快捷键")
	}
}
