// 宿主账号回执测试只注入本机设置故障，不读写业务模块表。所有写入按确定顺序串行模拟中断和迟到确认。
package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/crypto"
)

// openGitChangeStore 接收 t（*testing.T，负责资源回收），返回未装配业务模块的独占宿主库。
// 建库或初始化设备密钥失败时终止测试，确保账号恢复不依赖项目迁移或订阅者。
func openGitChangeStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	key, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(filepath.Join(dir, "host.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	// 测试结束时关闭独占连接，无参数和返回值，关闭错误计入本用例。
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	return st
}

// TestGitChangeRollback 接收 t（*testing.T，独占临时库的测试上下文），无返回值。
// 本地删除和远端恢复分别要求待办已创建和已撤销。任一次静默漏写造成部分提交或产生额外出站时失败。
func TestGitChangeRollback(t *testing.T) {
	st := openGitChangeStore(t)
	a, err := st.CreateGitAccount(GitAccountInput{Name: "中断恢复", Provider: GitProviderGitHub})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.db.Exec(`CREATE TRIGGER skip_intent BEFORE INSERT ON app_settings
 WHEN NEW.key GLOB 'local.git_account_change.v1.*' BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	if err = st.DeleteGitAccount(a.ID); err == nil {
		t.Fatal("账号删除遗漏待办仍报成功")
	}
	if _, err = st.GetGitAccount(a.ID); err != nil {
		t.Fatal("账号删除未回滚", err)
	}
	if _, err = st.db.Exec("DROP TRIGGER skip_intent"); err != nil {
		t.Fatal(err)
	}
	// 暂不装配订阅者，保留已出站但尚未通知的删除。恢复失败时不能只恢复账号。
	if err = st.DeleteGitAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = st.db.Exec(`CREATE TRIGGER skip_cancel BEFORE DELETE ON app_settings
 WHEN OLD.key GLOB 'local.git_account_change.v1.*' BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	if err = st.SyncUpsertGitAccount(*a, false); err == nil {
		t.Fatal("未取消删除通知仍报告恢复成功")
	}
	if _, err = st.GetGitAccount(a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("远端账号合入未回滚", err)
	}
	if _, err = st.db.Exec("DROP TRIGGER skip_cancel"); err != nil {
		t.Fatal(err)
	}
	if err = st.SyncUpsertGitAccount(*a, false); err != nil {
		t.Fatal(err)
	}
	if err = st.RecoverGitAccountChanges(); err != nil {
		t.Fatal(err)
	}
	var pending bool
	if err = st.db.QueryRow("SELECT EXISTS(SELECT 1 FROM app_settings WHERE key=?)", gitChangePrefix+a.ID).Scan(&pending); err != nil || pending {
		t.Fatal("恢复成功后仍遗留旧通知", err)
	}
	assertGitOutbox(t, st, SyncModPreferences, "git_account", a.ID, 2, true)
}

// TestGitChangeStaleProgress 接收 t（*testing.T，临时宿主库），无返回值。
// 用独立事务依次提交同一时间戳下的两次删除，模拟外部通知期间版本变化。旧进度覆盖、清除或复活待办均失败。
func TestGitChangeStaleProgress(t *testing.T) {
	st := openGitChangeStore(t)
	first := gitChange{id: "same", at: time.Now().UTC(), Event: "first"}
	next := gitChange{id: first.id, at: first.at, Event: "next"}
	for _, c := range []*gitChange{&first, &next} {
		tx, err := st.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err = st.saveGitChange(tx, c); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	first.Queued = true
	for _, done := range []bool{false, true} {
		first.Notified = done
		if err := st.acknowledgeGitChange(first); err == nil {
			t.Fatal("未识别过期回执")
		}
		if ok, err := next.current(st.db); err != nil || !ok {
			t.Fatal("新版本被过期回执覆盖或删除", err)
		}
	}
	// 远端墓碑对缺失账号幂等，同时撤销本机通知。随后收到旧的部分成功结果也不能重新插入。
	if err := st.SyncDeleteGitAccount(first.id); err != nil {
		t.Fatal(err)
	}
	first.Notified = false
	if err := st.acknowledgeGitChange(first); err == nil {
		t.Fatal("已取消的待办仍可更新")
	}
	var count int
	if err := st.db.QueryRow("SELECT COUNT(*) FROM app_settings WHERE key=?", gitChangePrefix+first.id).Scan(&count); err != nil || count != 0 {
		t.Fatal("旧版本复活了已取消的通知", count, err)
	}
}
