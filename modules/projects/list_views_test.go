// 项目视图的协议、并发和待登记保护。每个用例使用独立的模块迁移与偏好账本。
package projects

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"

	"dashbord/modules/projects/domain/listview"
)

// listViewSample 是不含执行目标的协议样本。重复标签用于核对规范化导出。
const listViewSample = `{"schema":1,"name":"  开发  ","layout":"compact","sort":"dirty","group":"*","tags":["b","a","a"],"flags":["ahead"],"archived":false,"source":"git","platform":"git.example:8443","run":"any","hidden":[],"width":320}`

// TestListViewIdentity 接收 t（测试上下文），无返回值。创建重试、过期覆盖、墓碑或出站身份不符合约定则失败。
func TestListViewIdentity(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	m := NewWithStore(st)
	cmd := viewCommand{Action: "create", ID: uuid.NewString(), View: json.RawMessage(listViewSample)}
	first, err := m.saveListView(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := m.saveListView(cmd); err != nil || first != got {
		t.Fatalf("创建重试改变版本 %s %v", got, err)
	}
	items, err := wb.ListSyncOutbox(SyncModPreferences)
	if err != nil || len(items) != 1 || items[0].EntityID != cmd.ID || items[0].EntityType != viewEntity || items[0].Deleted {
		t.Fatalf("视图出站身份错误 %v %v", items, err)
	}
	edit := viewCommand{Action: "replace", ID: cmd.ID, Expected: first, View: json.RawMessage(strings.Replace(listViewSample, "开发", "修复", 1))}
	second, err := m.saveListView(edit)
	if err != nil || first == second {
		t.Fatalf("覆盖失败 %v", err)
	}
	if _, err = m.saveListView(edit); !errors.Is(err, listview.ErrConflict) {
		t.Fatalf("未拦截旧版本 %v", err)
	}
	if err = wb.ClearOutbox(SyncModPreferences); err != nil {
		t.Fatal(err)
	}
	if _, err = m.saveListView(viewCommand{Action: "delete", ID: cmd.ID, Expected: second}); err != nil {
		t.Fatal(err)
	}
	if _, err = m.saveListView(cmd); !errors.Is(err, listview.ErrConflict) {
		t.Fatalf("旧创建请求复活视图 %v", err)
	}
	items, err = wb.ListSyncOutbox(SyncModPreferences)
	if err != nil || len(items) != 1 || items[0].EntityID != cmd.ID || !items[0].Deleted {
		t.Fatalf("墓碑错误 %v %v", items, err)
	}
}

// TestListViewPortable 接收 t（测试上下文），无返回值。协议越界、悬空组被清空、恢复重发或导出不一致则失败。
func TestListViewPortable(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	m := NewWithStore(st)
	id := uuid.NewString()
	for _, bad := range []string{
		strings.Replace(listViewSample, "{", `{"query":"/private/tmp",`, 1),
		strings.Replace(listViewSample, "git.example:8443", "https://user:pw@example/path", 1),
		strings.Replace(listViewSample, `"group":"*",`, "", 1),
		strings.Replace(listViewSample, `"ahead"`, `"unknown"`, 1),
		strings.Replace(listViewSample, "false", "null", 1),
	} {
		if _, err := decodeView([]byte(bad)); err == nil {
			t.Fatal("不应接受非法协议")
		}
	}
	raw := json.RawMessage(strings.Replace(listViewSample, "*", uuid.NewString(), 1))
	if _, err := m.saveListView(viewCommand{Action: "create", ID: id, View: raw}); !errors.Is(err, listview.ErrGroup) {
		t.Fatalf("人工新建引用不存在的组 %v", err)
	}
	if err := st.applyView(id, raw, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	ad := syncer.NewPreferencesAdapter(nil, m.PrefSpecs()...)
	all, err := ad.ExportAll(t.Context(), syncer.ExportOpts{})
	if err != nil || len(all) != 1 || !strings.Contains(string(all[0].Payload), `"tags":["a","b"]`) || strings.Contains(string(all[0].Payload), "revision") {
		t.Fatalf("规范快照错误 %v %v", all, err)
	}
	if err = st.removeView(id); err != nil {
		t.Fatal(err)
	}
	res, err := ad.RestoreSnapshot(t.Context(), all, syncer.ApplyOpts{})
	if err != nil || res.Restored != 1 {
		t.Fatalf("快照恢复失败 %v %v", res, err)
	}
	rec, err := ad.ExportEntity(t.Context(), viewEntity, id, syncer.ExportOpts{})
	if err != nil || rec == nil || rec.Hash != all[0].Hash {
		t.Fatalf("单条导出与全量不一致 %v", err)
	}
	if out, err := wb.ListSyncOutbox(SyncModPreferences); err != nil || len(out) != 0 {
		t.Fatalf("远端合入或快照恢复重发 %v %v", out, err)
	}
	list, err := st.listViews()
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("缺少恢复结果 %v", err)
	}
	if _, err = m.saveListView(viewCommand{Action: "replace", ID: id, Expected: list.Items[0].Revision, View: json.RawMessage(strings.Replace(string(raw), "开发", "未分配", 1))}); err != nil {
		t.Fatalf("不能编辑保留原组的视图 %v", err)
	}
}

// TestListViewPending 接收 t（测试上下文），无返回值。模拟业务提交后进程中断，待办被远端覆盖或补登重复则失败。
func TestListViewPending(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	id := uuid.NewString()
	// 独占临时库，单条插入原子重现提交点，不需要额外事务或跨连接锁。
	if _, err := st.db.Exec("INSERT INTO projects_list_views(id,revision,pending_at) VALUES(?,?,CURRENT_TIMESTAMP)", id, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if err := st.applyView(id, []byte(listViewSample), syncer.ApplyOpts{}); !errors.Is(err, errViewPending) {
		t.Fatalf("待登记删除被覆盖 %v", err)
	}
	if _, err := st.exportViews(syncer.ExportOpts{}); !errors.Is(err, errViewPending) {
		t.Fatalf("不应导出未确认的快照 %v", err)
	}
	for range 2 {
		if err := st.recoverViewChanges(); err != nil {
			t.Fatal(err)
		}
	}
	out, err := wb.ListSyncOutbox(SyncModPreferences)
	if err != nil || len(out) != 1 || out[0].EntityID != id || !out[0].Deleted {
		t.Fatalf("未正确补登 %v %v", out, err)
	}
}
