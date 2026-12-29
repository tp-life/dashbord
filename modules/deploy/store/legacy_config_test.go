// 独立库模拟部署配置在旧版重启、部分升级失败和修复重入时的行为。
package deploystore

import (
	"strings"
	"testing"
)

// TestLegacyConfigRepair 用 t（*testing.T）验证旧密文、明文、分页和故障恢复，无返回值。
// 任一事务部分提交、未知字段丢失、重复加密、版本变化或写入同步账本均使测试失败。
func TestLegacyConfigRepair(t *testing.T) {
	f := openFixture(t)
	db, c := f.wb.DB(), f.wb.Cipher()
	const payload = `[{"key":"A","value":"B","future":true}]`
	inner, err := c.Encrypt(payload)
	if err != nil {
		t.Fatal(err)
	}
	outer, err := c.Encrypt("enc:" + inner)
	if err != nil {
		t.Fatal(err)
	}
	// 夹具独占单连接，批量构造跨两页的数据。第二行拒绝更新，验证同页第一行也会回滚。
	if _, err := db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<65)
		INSERT INTO deployments(id, project_id, host_id, remote_dir, process_mode, env_vars_json,
			config_files_json, caddy_config_json, created_at, updated_at)
		SELECT printf('d%02d',n),'p','h','/app','systemd',?,'[]','{}',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP FROM seq`,
		"enc:v1:"+outer); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER reject_repair BEFORE UPDATE ON deployments WHEN OLD.id='d02'
		BEGIN SELECT RAISE(ABORT, 'interrupted'); END`); err != nil {
		t.Fatal(err)
	}
	if err := RepairLegacyConfig(db, c); err == nil {
		t.Fatal("未报告修复事务失败")
	}
	var before string
	if err := db.QueryRow("SELECT config_files_json FROM deployments WHERE id='d01'").Scan(&before); err != nil || before != "[]" {
		t.Fatal("失败页发生了部分提交", err)
	}
	if _, err := db.Exec("DROP TRIGGER reject_repair"); err != nil {
		t.Fatal(err)
	}
	if err := RepairLegacyConfig(db, c); err != nil {
		t.Fatal(err)
	}
	// 两次独立读取之间只执行一次重入修复，无并发写入，无需跨两次读取持锁。
	var first [3]string
	for pass := 0; pass < 2; pass++ {
		var got [3]string
		if err := db.QueryRow(`SELECT env_vars_json, config_files_json, caddy_config_json FROM deployments
			WHERE id='d65' AND updated_at=created_at`).Scan(&got[0], &got[1], &got[2]); err != nil {
			t.Fatal(err)
		}
		for i, want := range []string{payload, "[]", "{}"} {
			plain, err := c.Decrypt(strings.TrimPrefix(got[i], "enc:v1:"))
			if err != nil || plain != want || !strings.HasPrefix(got[i], "enc:v1:") {
				t.Fatalf("第 %d 列未保留完整原文", i)
			}
		}
		if pass == 1 && got != first {
			t.Fatal("重入改写了已有密文")
		}
		first = got
		if pass == 0 {
			if err := RepairLegacyConfig(db, c); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n, err := f.wb.PendingOutboxCount("projects"); err != nil || n != 0 {
		t.Fatal("本机修复产生了同步变更", err)
	}
}
