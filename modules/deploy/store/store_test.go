package deploystore

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"

	"dashbord/modules/hostkit/model"
)

type fixture struct {
	wb       *wbstore.Store
	st       *Store
	projects map[string]model.Project // projects' records (the GetProject hook)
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
	f := &fixture{wb: wb, projects: map[string]model.Project{}}
	f.st = NewStore(wb, Hooks{
		GetProject: func(id string) (*model.Project, error) {
			p, ok := f.projects[id]
			if !ok {
				return nil, sql.ErrNoRows
			}
			return &p, nil
		},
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

func TestHostsDeploymentsAndHooks(t *testing.T) {
	f := openFixture(t)
	p := &model.Project{ID: "p-api", Name: "api", Slug: "api", ServiceType: "binary", Kind: model.ProjectKindDeploy}
	f.projects[p.ID] = *p
	h1, err := f.st.CreateHost(HostInput{Name: "edge", Host: "10.0.0.1", Username: "root", AuthType: "managed_key", SSHKeyID: "k1"})
	if err != nil {
		t.Fatal(err)
	}
	if h1.SSHKeyName != "vault-k1" || h1.KeyContent != "PEM" || h1.ManagedKeyPassphrase != "pp" {
		t.Fatalf("managed key not resolved: %+v", h1)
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
	// A deployment whose project is gone is hidden, like the former projects JOIN.
	if _, err := f.wb.DB().Exec(`UPDATE deployments SET project_id='gone' WHERE id=?`, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.GetDeployment(d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("orphan deployment: %v", err)
	}
	if list, _ := f.st.ListDeployments("", ""); len(list) != 0 {
		t.Fatalf("orphan listed: %+v", list)
	}

	if err := f.st.DeleteHost(h1.ID); err == nil {
		t.Fatal("deleting a jump host in use must fail")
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
