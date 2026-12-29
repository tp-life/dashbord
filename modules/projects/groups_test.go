// 项目组回归只使用项目自己的迁移库和内核协议。两个临时工作台分别模拟一台设备，不依赖仓库或其他业务模块。
package projects

import (
	"errors"
	"testing"

	"dashbord/modules/projects/domain/organization"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// TestGroupMembershipRecovery 接收 t（*testing.T），无返回值。检查解散、改组、主动解绑、旧版本与快照恢复。
func TestGroupMembershipRecovery(t *testing.T) {
	ctx := t.Context()
	_, s := openTestProjectsStore(t)
	// save 接收 cmd（单项命令），返回已保存的实体标识。写入或登记失败则终止。
	save := func(cmd groupCommand) string {
		t.Helper()
		id, err := s.changeGroup(ctx, cmd)
		if err != nil {
			t.Fatal(cmd.Action, err)
		}
		return id
	}
	// group 按 id（字符串）返回当前组和版本。单条只读语句不需额外写锁，读取失败终止。
	group := func(id string) projectGroup {
		t.Helper()
		g, err := scanProjectGroup(s.db.QueryRow(groupSelect+" WHERE id=?", id))
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	a := group(save(groupCommand{Action: "create", Name: "  原组 "}))
	b := group(save(groupCommand{Action: "create", Name: "新组"}))
	// move 根据 id（项目）和 target（目标组，零值表示解除）生成页面看到的条件命令，读取失败终止。
	move := func(id string, target projectGroup) groupCommand {
		t.Helper()
		index, err := s.groupCatalog(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, ref := range index.Members {
			if ref.ProjectID == id {
				return groupCommand{Action: "assign", ProjectID: id, Previous: ref.GroupID, Expected: ref.UpdatedAt, ID: target.ID, TargetVersion: target.UpdatedAt}
			}
		}
		t.Fatal("项目丢失")
		return groupCommand{}
	}
	var ids []string
	for _, name := range []string{"alpha 未改动", "beta 非 Git 项目", "gamma 不再关联"} {
		p, err := s.CreateProject(Project{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		save(move(p.ID, a))
		ids = append(ids, p.ID)
	}
	stale := move(ids[1], projectGroup{})
	save(groupCommand{Action: "dissolve", ID: a.ID, Expected: a.UpdatedAt})
	hidden := group(a.ID)
	if hidden.Active() || hidden.Name != "原组" {
		t.Fatal("解散状态不正确")
	}
	save(move(ids[1], b))
	save(move(ids[2], projectGroup{}))
	if _, err := s.changeGroup(ctx, stale); !errors.Is(err, errRemovalConflict) {
		t.Fatal("旧版本覆盖了改组", err)
	}
	if _, err := s.changeGroup(ctx, move(ids[2], a)); !errors.Is(err, organization.ErrTarget) {
		t.Fatal("允许加入已解散组", err)
	}
	save(groupCommand{Action: "restore", ID: a.ID, Expected: hidden.UpdatedAt, Batch: hidden.Life.Batch})
	records, err := NewProjectsAdapter(s).ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	wb, dst := openTestProjectsStore(t)
	target := NewProjectsAdapter(dst)
	if _, err = target.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{a.ID, b.ID, ""} {
		p, err := dst.GetProjectForSync(ids[i])
		if err != nil || p.GroupID != want {
			t.Fatal("恢复覆盖了后设的归属", i, err)
		}
	}
	catalog, err := dst.groupCatalog(ctx)
	if err != nil || len(catalog.Groups) != 2 || !catalog.Groups[0].Active() || !catalog.Groups[1].Active() {
		t.Fatal("组或恢复批次缺失", err)
	}
	if pending, err := wb.ListSyncOutbox(SyncModProjects); err != nil || len(pending) != 0 {
		t.Fatal("基础快照写入产生回环", err)
	}
}

// TestGroupOfflineMerge 接收 t（*testing.T），无返回值。模拟两端从同一组离线改名和解散，丢名、复活或重复回推时失败。
func TestGroupOfflineMerge(t *testing.T) {
	ctx := t.Context()
	_, left := openTestProjectsStore(t)
	_, right := openTestProjectsStore(t)
	a, b := NewProjectsAdapter(left), NewProjectsAdapter(right)
	id, err := left.changeGroup(ctx, groupCommand{Action: "create", Name: "初始"})
	if err != nil {
		t.Fatal(err)
	}
	// export 根据 adapter（当前设备）导出稳定组标识的正文，返回增量记录，缺失立即终止。
	export := func(adapter *ProjectsAdapter) syncer.ChangeRecord {
		t.Helper()
		row, err := adapter.ExportEntity(ctx, "group", id, syncer.ExportOpts{})
		if err != nil || row == nil {
			t.Fatal("项目组未导出", err)
		}
		return *row
	}
	initial := export(a)
	initial.HLC = "1800000000000-00001-left"
	if _, err = b.ApplyRemote(ctx, initial, nil, syncer.ApplyOpts{LocalDeviceID: "right"}); err != nil {
		t.Fatal(err)
	}
	for s, op := range map[*Store]string{left: "rename", right: "dissolve"} {
		index, err := s.groupCatalog(ctx)
		if err != nil || len(index.Groups) != 1 {
			t.Fatal(err)
		}
		if _, err = s.changeGroup(ctx, groupCommand{Action: op, ID: id, Name: "新名称", Expected: index.Groups[0].UpdatedAt}); err != nil {
			t.Fatal(err)
		}
	}
	base := &wbstore.SyncState{BaseHash: initial.Hash, BaseHLC: initial.HLC, FieldHLCs: initial.FieldHLCs, LocalDirty: true}
	remote := export(b)
	remote.BaseHLC, remote.HLC = initial.HLC, "1800000001000-00001-right"
	if _, err = a.ApplyRemote(ctx, remote, base, syncer.ApplyOpts{LocalDeviceID: "left"}); err != nil {
		t.Fatal(err)
	}
	merged := export(a)
	merged.BaseHLC, merged.HLC = initial.HLC, "1800000002000-00001-left"
	if _, err = b.ApplyRemote(ctx, merged, base, syncer.ApplyOpts{LocalDeviceID: "right"}); err != nil {
		t.Fatal(err)
	}
	index, err := right.groupCatalog(ctx)
	if err != nil || len(index.Groups) != 1 || index.Groups[0].Name != "新名称" || index.Groups[0].Active() || export(b).Hash != merged.Hash {
		t.Fatal("两端未同时保留新名称和解散状态", err)
	}
	stable := &wbstore.SyncState{BaseHash: merged.Hash, BaseHLC: merged.HLC, FieldHLCs: merged.FieldHLCs}
	if result, err := b.ApplyRemote(ctx, merged, stable, syncer.ApplyOpts{LocalDeviceID: "right"}); err != nil || result.NeedsPush {
		t.Fatal("同一版本重放触发回推", err)
	}
}
