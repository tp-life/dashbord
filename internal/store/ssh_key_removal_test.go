// 密钥库测试仅使用宿主拥有的偏好表与同步账本。部署的绑定保护在部署自己的独立夹具中验证。
package store

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/crypto"
)

// TestManagedKeyRemovalRecovery 接收 t（*testing.T），无返回值。事务半提交、账号误删、待办未补登或远端恢复后误发墓碑时失败。
func TestManagedKeyRemovalRecovery(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(filepath.Join(dir, "prefs.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	key := SSHKey{ID: "key-a", Name: "元信息"}
	if err = st.SyncUpsertSSHKey(key); err != nil {
		t.Fatal(err)
	}
	acct, err := st.CreateGitAccount(GitAccountInput{Name: "工作账号", Provider: GitProviderGitHub, SSHKeyID: key.ID})
	if err != nil {
		t.Fatal(err)
	}
	// 以临时触发器阻断宿主的一次本地写入，无其他并发连接。失败后必须同时保留密钥和原账号绑定。
	if _, err = st.db.Exec(`CREATE TRIGGER block_unbind BEFORE UPDATE OF ssh_key_id ON git_accounts BEGIN SELECT RAISE(ABORT,'blocked'); END`); err != nil {
		t.Fatal(err)
	}
	if err = st.deleteManagedKey(key.ID); err == nil {
		t.Fatal("账号解绑失败却报告成功")
	}
	if _, err = st.GetSSHKey(key.ID); err != nil {
		t.Fatal("密钥未回滚", err)
	}
	if got, err := st.GetGitAccount(acct.ID); err != nil || got.SSHKeyID != key.ID {
		t.Fatal("账号未回滚", err)
	}
	// 仅阻断密钥登记，确认已经提交的账号能独立登记并且失败项可以重启补登。
	if _, err = st.db.Exec(`DROP TRIGGER block_unbind;
        CREATE TRIGGER block_key BEFORE INSERT ON sync_outbox WHEN NEW.entity_type='ssh_key' BEGIN SELECT RAISE(ABORT,'blocked'); END`); err != nil {
		t.Fatal(err)
	}
	if err = st.deleteManagedKey(key.ID); err == nil {
		t.Fatal("未暴露登记失败")
	}
	if _, err = st.GetSSHKey(key.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("已删除密钥仍存在", err)
	}
	if got, err := st.GetGitAccount(acct.ID); err != nil || got.SSHKeyID != "" {
		t.Fatal("账号解绑未提交", err)
	}
	if _, err = st.db.Exec("DROP TRIGGER block_key"); err != nil {
		t.Fatal(err)
	}
	if err = st.RecoverSSHKeyRemovals(); err != nil {
		t.Fatal(err)
	}
	// 第二次中断后由远端同标识恢复覆盖待办，不能把第一轮的墓碑再次补发。
	if err = st.SyncUpsertSSHKey(key); err != nil {
		t.Fatal(err)
	}
	if _, err = st.db.Exec(`CREATE TRIGGER block_key BEFORE INSERT ON sync_outbox WHEN NEW.entity_type='ssh_key' BEGIN SELECT RAISE(ABORT,'blocked'); END`); err != nil {
		t.Fatal(err)
	}
	if err = st.deleteManagedKey(key.ID); err == nil {
		t.Fatal("缺少第二次中断")
	}
	if err = st.SyncUpsertSSHKey(key); err != nil {
		t.Fatal(err)
	}
	if _, err = st.db.Exec("DROP TRIGGER block_key"); err != nil {
		t.Fatal(err)
	}
	if err = st.RecoverSSHKeyRemovals(); err != nil {
		t.Fatal(err)
	}
	pending, err := st.ListSyncOutbox(SyncModPreferences)
	if err != nil {
		t.Fatal(err)
	}
	keys, accounts := 0, 0
	for _, item := range pending {
		if item.EntityType == "ssh_key" && item.EntityID == key.ID && item.Deleted {
			keys++
		}
		if item.EntityType == "git_account" && item.EntityID == acct.ID && !item.Deleted {
			accounts++
		}
	}
	if keys != 1 || accounts != 2 {
		t.Fatalf("登记条数不符，密钥 %d，账号 %d", keys, accounts)
	}
}
