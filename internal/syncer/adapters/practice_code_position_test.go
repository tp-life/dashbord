// 用独立设备验证仓库弱引用。同步和备份均不依赖本机源码提供方，也不传送任何源码内容。
package adapters_test

import (
	"dashbord/internal/store"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
	"strings"
	"testing"
)

// TestPracticeCodePosition 接收测试上下文 t，无返回值。导入后同步、重复推送、两种归档恢复任一步出错都会失败。
func TestPracticeCodePosition(t *testing.T) {
	ctx := t.Context()
	backend := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "pin-a", backend), newPracticeDevice(t, "pin-b", backend)
	id := uuid.NewString()
	pin := domain.MaterialSource{Format: "repository", Repo: uuid.NewString(), Path: "path.c", Edition: strings.Repeat("a", 40), Line: 2, Symbol: "start"}
	row, err := domain.NextMaterial(nil, nil, domain.MaterialCommand{ID: id, Material: id, Value: domain.MaterialValue{Title: "入口", Source: pin, Progress: domain.MaterialProgress{State: "reading"}}}, 1700000000)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := syncer.CanonicalHash(row)
	if err != nil {
		t.Fatal(err)
	}
	// 以外部恢复记录模拟离线仓库，不借用业务模块的存储或能力。恢复事务成功后按本地变更登记一次。
	source := newPracticeAdapter(t, a.st)
	baseline, err := source.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = source.RestoreSnapshot(ctx, append(baseline, syncer.ChangeRecord{EntityType: "material", EntityID: id, Hash: digest, Payload: raw}), syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	a.st.RecordSyncChange(store.SyncModPractice, "material", id, false)
	for i, d := range []*testDevice{a, b, a, b} {
		run, err := d.eng.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		stat := run.Modules[store.SyncModPractice]
		if stat.Error != "" || i == 3 && stat.Pushed != 0 {
			t.Fatal(stat)
		}
	}
	// check 接收独立设备指针 d，无返回值。只读查询核对同一修订，不需要写锁，不得触发回环。
	check := func(d *testDevice) {
		t.Helper()
		rows, err := d.st.PracticeStore().MaterialRevisions(id)
		if err != nil || len(rows) != 1 || rows[0].Value.Source != pin {
			t.Fatal("定位未保留", rows, err)
		}
	}
	check(b)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		scope, err := source.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := source.ExportAll(scope, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		d := newPracticeDevice(t, purpose, syncer.NewMemoryBackend())
		if _, err = newPracticeAdapter(t, d.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		check(d)
	}
}
