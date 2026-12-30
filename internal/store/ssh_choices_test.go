// 本文件用临时偏好库验证宿主的项目密钥投影，禁止使用真实私钥或访问用户目录。
package store

import (
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/crypto"
)

// TestProjectSSHKeyChoicesV1 接收 t（*testing.T），无返回值。查询解密、顺序不稳定或返回只有元数据的标识时失败。
func TestProjectSSHKeyChoicesV1(t *testing.T) {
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
	// 单语句写入独占的测试库，无并发写入或额外事务。不可解密的占位符用于确认列表没有尝试读取正文。
	_, err = st.db.Exec(`INSERT INTO ssh_keys(id,name,private_key_enc,created_at,updated_at) VALUES
		('b','alpha','fixture',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
		('c','remote','',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
		('a','Alpha','fixture',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.ProjectsStoreHooks().SSHKeyChoicesV1(t.Context())
	if err != nil || len(got) != 2 || got[0].ID != "a" || got[0].Name != "Alpha" || got[1].ID != "b" {
		t.Fatalf("候选范围或排序异常 %v %v", got, err)
	}
}
