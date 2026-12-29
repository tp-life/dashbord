// 学习数据保护的最小回归。所有数据来自测试临时目录，禁止在用户数据库上注入故障。
package practice

import (
	"errors"
	"testing"

	"github.com/tp-life/workbench/syncer"
)

// TestPracticeRecoveryBoundary 接收 t（测试上下文），无返回值。授权串用或恢复中途失败后改动原库时失败。
func TestPracticeRecoveryBoundary(t *testing.T) {
	wb, st := openTestPracticeStore(t)
	ad := NewPracticeAdapter(st)
	ctx := t.Context()
	if _, err := st.SavePracticeInterview(PracticeInterview{Topic: "私密内容"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SavePracticeDraft("demo", "旧稿"); err != nil {
		t.Fatal(err)
	}
	if err := st.SavePracticeLocalSettings(PracticeLocalSettings{InterviewSync: true}); err != nil {
		t.Fatal(err)
	}
	// archive 接收归档用途并返回冻结记录，准备或导出失败时终止用例。空用途代表普通同步。
	archive := func(purpose string) []syncer.ChangeRecord {
		t.Helper()
		scope := ctx
		var err error
		if purpose != "" {
			scope, err = ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
			if err != nil {
				t.Fatal(err)
			}
		}
		records, err := ad.ExportAll(scope, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		return records
	}
	for _, purpose := range []string{"", "module_snapshot", "full_backup", "pre_restore_guard"} {
		found := false
		for _, r := range archive(purpose) {
			found = found || r.EntityType == "interview"
		}
		if found != (purpose == "" || purpose == "pre_restore_guard") {
			t.Fatal("授权不符", purpose)
		}
	}
	if err := st.SavePracticeLocalSettings(PracticeLocalSettings{InterviewBackup: true}); err != nil {
		t.Fatal(err)
	}
	records := archive("full_backup")
	// 刻意丢失一条非必要记录，剩余实体的独立哈希仍是正确的，清单必须拒绝整份残缺备份。
	if _, err := ad.RestoreSnapshot(ctx, records[1:], syncer.ApplyOpts{}); err == nil {
		t.Fatal("残缺归档未被拒绝")
	}
	if err := st.SavePracticeDraft("demo", "新稿"); err != nil {
		t.Fatal(err)
	}
	// 偏好位于草稿之后，故障触发时新稿已经被删除并写入旧稿，只有整笔回滚才会留下新稿。
	if _, err := wb.DB().Exec("CREATE TRIGGER practice_fail BEFORE INSERT ON practice_preferences BEGIN SELECT RAISE(ABORT,'故障注入'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := ad.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err == nil {
		t.Fatal("未阻止部分恢复")
	}
	if draft, err := st.GetPracticeDraft("demo"); err != nil || draft.Code != "新稿" {
		t.Fatal("原稿未保留", err)
	}
	if _, err := wb.DB().Exec("DROP TRIGGER practice_fail"); err != nil {
		t.Fatal(err)
	}
	if _, err := ad.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if draft, err := st.GetPracticeDraft("demo"); err != nil || draft.Code != "旧稿" {
		t.Fatal("未恢复旧稿", err)
	}
	if _, err := st.saveVersion(ctx, "demo", "过期页面", "new"); !errors.Is(err, errDraftChanged) {
		t.Fatal("旧版本可覆盖已恢复的草稿", err)
	}
}
