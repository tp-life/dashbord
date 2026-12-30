// 通过项目对外提供的偏好接口和宿主同步引擎验收独立键位，设备间不共享表、内存或临时焦点。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"dashbord/internal/store"
	wbsync "github.com/tp-life/workbench/syncer"
)

// shortcuts 接收 t（测试上下文）及 patch（要替换的键位），返回读取时的键位。每次编辑基于本机页面版本，读写失败终止用例。
func (d *listViewDevice) shortcuts(t *testing.T, patch map[string]string) map[string]string {
	t.Helper()
	const path = "/projects-hub/shortcuts"
	w := httptest.NewRecorder()
	d.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	var set struct {
		Items     []struct{ ID, Key string }
		Revisions map[string]string
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &set) != nil {
		t.Fatalf("读取快捷键失败 %s", w.Body.String())
	}
	keys := map[string]string{}
	for _, item := range set.Items {
		keys[item.ID] = item.Key
	}
	if patch == nil {
		return keys
	}
	for id, key := range patch {
		keys[id] = key
	}
	body, err := json.Marshal(map[string]any{"expected": set.Revisions, "keys": keys})
	if err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	d.router.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("保存快捷键失败 %s", w.Body.String())
	}
	return keys
}

// TestProjectShortcutPreferences 接收 t（测试上下文），无返回值。验证不同动作离线合并、同一动作冲突、删除、零上传与整机恢复。
// 键位无跨模块引用，关闭项目数据通道也应独立工作。
func TestProjectShortcutPreferences(t *testing.T) {
	be := wbsync.NewMemoryBackend()
	a, b := newViewDevice(t, be, "A", false), newViewDevice(t, be, "B", false)
	a.shortcuts(t, map[string]string{"task": "x"})
	b.shortcuts(t, map[string]string{"help": ""})
	syncViewDevices(t, a, b, a, b)
	for _, d := range []*listViewDevice{a, b} {
		keys := d.shortcuts(t, nil)
		if keys["task"] != "x" || keys["help"] != "" || len(keys) != 9 {
			t.Fatalf("离线改动丢失 %v", keys)
		}
	}
	a.shortcuts(t, map[string]string{"task": "y"})
	b.shortcuts(t, map[string]string{"task": "z"})
	syncViewDevices(t, a, b, a, b)
	key := a.shortcuts(t, nil)["task"]
	if key != b.shortcuts(t, nil)["task"] || key != "y" && key != "z" {
		t.Fatal("同一动作未收敛")
	}
	b.shortcuts(t, map[string]string{"task": "n"})
	syncViewDevices(t, b, a, b)
	if a.shortcuts(t, nil)["task"] != "n" {
		t.Fatal("删除覆盖没有恢复默认")
	}
	be.ResetStats()
	syncViewDevices(t, a, b)
	if be.UploadedBytes != 0 {
		t.Fatalf("收敛后上传 %d 字节", be.UploadedBytes)
	}
	backup, err := a.engine.CreateDeviceBackup(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	c := newViewDevice(t, be, "C", false)
	if _, err = c.engine.RestoreDeviceBackup(t.Context(), backup["key"].(string), []string{store.SyncModPreferences}); err != nil {
		t.Fatal(err)
	}
	if got := c.shortcuts(t, nil); len(got) != 9 || got["help"] != "" || got["task"] != "n" {
		t.Fatalf("恢复后的键位错误 %v", got)
	}
}
