// 迁移中断演练使用测试进程自己的临时文件。只在专用子进程内中断，避免影响测试主进程与用户数据库。
package practice

import (
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"
)

// openUpgradeCopy 接收测试上下文 t、临时目录 dir（string）及是否独立缓存 separate（bool），返回独立的工作台存储。
// 主库与缓存分别持有连接，单库场景限制为一条连接，防止借用第二条连接掩盖事务嵌套问题。打开失败直接终止。
func openUpgradeCopy(t *testing.T, dir string, separate bool) *wbstore.Store {
	t.Helper()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "key"))
	if err != nil {
		t.Fatal(err)
	}
	// connect 接收数据库文件名，返回临时 SQLite 连接池，测试结束自动关闭。打开失败即终止。
	connect := func(file string) *sql.DB {
		t.Helper()
		db, err := sql.Open("sqlite", filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	var opts []wbstore.WrapOption
	if separate {
		opts = append(opts, wbstore.WithCacheDB(connect("cache.db")))
	}
	wb, err := wbstore.Wrap(connect("main.db"), cipher, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return wb
}

// TestPracticeInterruptedMigration 接收测试上下文 t，无返回值。模拟独立缓存和单库模式下迁移 v32 的主库提交前进程退出。
// 退出后缓存库允许领先一步，主库绝不能推进版本或留下部分写入。重开和重复升级后按业务接口验证原稿与缓存表。
func TestPracticeInterruptedMigration(t *testing.T) {
	const key = "PRACTICE_MIGRATION_TEST_CHILD"
	const killed = 73
	if mode := os.Getenv(key); mode == "single" || mode == "separate" {
		// 子进程必须在父测试新建的临时目录内。独占创建的标志文件只供此次运行使用，未收到标志时拒绝开库。
		if err := os.Remove("practice-upgrade-test.ready"); err != nil {
			t.Fatal(err)
		}
		wb := openUpgradeCopy(t, ".", mode == "separate")
		migrations := Migrations()
		for i := range migrations {
			if migrations[i].Version != 32 {
				continue
			}
			// 此回调接收当前主库事务 tx，写入错误原样返回。成功即退出，故意跳过提交、回滚和清理，模拟进程崩溃。
			migrations[i].UpFunc = func(tx *sql.Tx) error {
				if _, err := tx.Exec("UPDATE practice_drafts SET code='迁移未提交' WHERE slug='two-sum'"); err != nil {
					return err
				}
				os.Exit(killed)
				return nil
			}
		}
		t.Fatal("未触发预期中断", wb.MigrateModule("practice", migrations))
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"single", "separate"} {
		// 每种模式使用两个互不共享连接的进程。父进程在启动子进程前关闭创建样本时的所有连接，排除锁干扰。
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			separate := mode == "separate"
			if !t.Run("准备旧库", func(t *testing.T) {
				wb := openUpgradeCopy(t, dir, separate)
				old := Migrations()[:1]
				old[0].UpSQL = string(legacyFixture(t, "main.sql"))
				old[0].CacheUpSQL = string(legacyFixture(t, "cache.sql"))
				if err := wb.MigrateModule("practice", old); err != nil {
					t.Fatal(err)
				}
				if _, err := wb.DB().Exec(string(legacyFixture(t, "records.sql"))); err != nil {
					t.Fatal(err)
				}
			}) {
				return
			}
			if err := os.WriteFile(filepath.Join(dir, "practice-upgrade-test.ready"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestPracticeInterruptedMigration$")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), key+"="+mode)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != killed {
				t.Fatalf("中断点错误 %v %s", err, output)
			}
			wb := openUpgradeCopy(t, dir, separate)
			if version, err := wb.ModuleSchemaVersion("practice"); err != nil || version != 31 {
				t.Fatal("未提交版本仍可见", version, err)
			}
			for range 2 {
				if err := wb.MigrateModule("practice", Migrations()); err != nil {
					t.Fatal(err)
				}
				d, err := NewStore(wb).GetPracticeDraft("two-sum")
				if err != nil || d.Code != "旧版未提交草稿" {
					t.Fatal("崩溃后原稿被覆盖", err)
				}
				var n int
				if err := wb.CacheDB().QueryRow("SELECT count(*) FROM practice_draft_ancestor").Scan(&n); err != nil || n != 0 {
					t.Fatal("缓存未恢复", n, err)
				}
			}
		})
	}
}
