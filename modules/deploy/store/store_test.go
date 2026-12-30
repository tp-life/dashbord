// 部署仓储使用独立单连接数据库和本模块声明的测试端口，不加载其他业务模块。
package deploystore

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"
)

type fixture struct {
	wb       *wbstore.Store
	st       *Store
	projects map[string]Project // projects' records (the GetProject hook)
	deleted  []string
}

func openFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "deploy.db"), cip)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	// The flagship database has one connection; hooks must not run while rows are open.
	wb.DB().SetMaxOpenConns(1)
	if err := wb.MigrateModule("deploy", Migrations()); err != nil {
		t.Fatal(err)
	}
	if err := SeedBuiltinInitScripts(wb.DB()); err != nil {
		t.Fatal(err)
	}
	f := &fixture{wb: wb, projects: map[string]Project{}}
	f.st = NewStore(wb, Hooks{
		GetProject: func(id string) (*Project, error) {
			p, ok := f.projects[id]
			if !ok {
				return nil, sql.ErrNoRows
			}
			return &p, nil
		},
		// 接收 id（密钥标识），只允许夹具预置的 k1，返回是否存在，无错误。
		ManagedKeyExists: func(id string) (bool, error) { return id == "k1", nil },
		ManagedKey: func(id string) (ManagedKey, bool) {
			// A real vault lookup runs its own query.
			var n int
			_ = wb.DB().QueryRow(`SELECT COUNT(*) FROM hosts`).Scan(&n)
			return ManagedKey{Name: "vault-" + id, PrivateKey: "PEM", Passphrase: "pp"}, true
		},
		OnHostDeleted: func(id string) { f.deleted = append(f.deleted, id) },
	})
	return f
}

// TestHostsDeploymentsAndHooks 用 t（*testing.T）验证主机和实例的弱引用及只读降级。
// 无返回值。连接阻塞、目标解析错误、项目失效后实例不可见或产生同步回环均失败。
func TestHostsDeploymentsAndHooks(t *testing.T) {
	f := openFixture(t)
	p := &Project{ID: "p-api", Name: "api", Slug: "api", ServiceType: "binary"}
	f.projects[p.ID] = *p
	h1, err := f.st.CreateHost(HostInput{Name: "edge", Host: "10.0.0.1", Username: "root", AuthType: "managed_key", SSHKeyID: "k1"})
	if err != nil {
		t.Fatal(err)
	}
	if h1.SSHKeyName != "vault-k1" || h1.KeyContent != "PEM" || h1.ManagedKeyPassphrase != "pp" {
		t.Fatalf("managed key not resolved: %+v", h1)
	}
	// 编辑主机只保留托管标识。一次单行查询核对密文列，无并发写入，无需事务。
	edit := HostInput{Name: "edge", Host: h1.Host, Username: "root", AuthType: "managed_key", SSHKeyID: "k1"}
	if _, err = f.st.UpdateHost(h1.ID, edit); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err = f.st.db.QueryRow("SELECT key_content_enc FROM hosts WHERE id=?", h1.ID).Scan(&stored); err != nil || stored != "" {
		t.Fatal("编辑主机时复制了托管私钥", err)
	}
	edit.SSHKeyID = "missing"
	if _, err = f.st.UpdateHost(h1.ID, edit); err == nil {
		t.Fatal("新绑定缺失的密钥仍被接受")
	}
	h2, err := f.st.CreateHost(HostInput{Name: "core", Host: "10.0.0.2", Username: "root", JumpHostID: h1.ID})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		hosts, err := f.st.ListHosts()
		if err != nil || len(hosts) != 2 {
			t.Errorf("ListHosts: %v %d", err, len(hosts))
			return
		}
		for _, h := range hosts {
			if h.ID == h2.ID && (len(h.JumpChain) != 1 || h.JumpChain[0].SSHKeyName != "vault-k1") {
				t.Errorf("jump chain: %+v", h.JumpChain)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("ListHosts deadlocked on the single connection")
	}

	d, err := f.st.CreateDeployment(Deployment{ProjectID: p.ID, HostID: h2.ID})
	if err != nil {
		t.Fatal(err)
	}
	if d.ProjectName != "api" || d.ProjectSlug != "api" || d.HostName != "core" || d.ServiceName == "" {
		t.Fatalf("deployment: %+v", d)
	}
	list, err := f.st.ListDeployments("", "")
	if err != nil || len(list) != 1 || list[0].ProjectName != "api" {
		t.Fatalf("ListDeployments: %v %+v", err, list)
	}
	// 只删除模拟项目映射，保留原始部署记录。不可解析时可以查看，不能猜测执行目标。
	delete(f.projects, p.ID)
	if _, err := f.st.GetDeployment(d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("无法解析项目时不应允许执行", err)
	}
	if list, err := f.st.ListDeployments("", ""); err != nil || len(list) != 1 || list[0].ID != d.ID || list[0].ProjectSlug != "" || list[0].ProjectName == "" {
		t.Fatal("缺失项目的实例应在运维列表可见", err)
	}
	// 模拟新设备只收到部署快照。重放不能要求项目已到达，也不能把本机服务状态带入备份。
	row, err := f.st.GetDeploymentForSync(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.st.SyncDeleteDeployment(d.ID); err != nil {
		t.Fatal(err)
	}
	if err = f.wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = f.st.SyncUpsertDeployment(*row, false); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := f.wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal("恢复产生出站", n, err)
	}
	f.projects[p.ID] = *p
	if restored, err := f.st.GetDeployment(d.ID); err != nil || restored.ProjectName != p.Name {
		t.Fatal("项目恢复后未重新解析关联", err)
	}

	if err := f.st.DeleteHost(h1.ID); err == nil {
		t.Fatal("不能删除仍被引用的跳板机")
	}
	if err := f.st.DeleteHost(h2.ID); err == nil || len(f.deleted) != 0 {
		t.Fatal("机器仍有部署时应拒绝删除且不发送删除事件")
	}
	if err := f.st.DeleteDeployment(d.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.st.DeleteHost(h2.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.deleted) != 1 || f.deleted[0] != h2.ID {
		t.Fatalf("OnHostDeleted: %v", f.deleted)
	}
	if n, _ := f.wb.PendingOutboxCount(SyncModHosts); n == 0 {
		t.Fatal("host changes must be recorded for sync")
	}
	scripts, err := f.st.ListInitScripts()
	if err != nil || len(scripts) == 0 {
		t.Fatalf("builtin init scripts: %v %d", err, len(scripts))
	}
}
