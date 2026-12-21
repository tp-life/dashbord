// Package deploytest provides a standalone records.Records for the deploy module's tests: the real
// deploy, projects and frp stores on a fresh kernel database, plus in-memory stand-ins for the
// records the flagship keeps itself (SSH key vault, Cloudflare and host quick-action settings).
package deploytest

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"

	"github.com/tp-life/dashbord/modules/deploy/records"
	deploystore "github.com/tp-life/dashbord/modules/deploy/store"
	modfrp "github.com/tp-life/dashbord/modules/frp"
	"github.com/tp-life/dashbord/modules/hostkit/model"
	"github.com/tp-life/dashbord/modules/localsvc"
	projects "github.com/tp-life/dashbord/modules/projects"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
)

// Embedded store names (the three packages all call their store Store).
type (
	Deploy   = deploystore.Store
	Projects = projects.Store
	Frp      = modfrp.Store
)

// Records implements records.Records for tests.
type Records struct {
	*Deploy
	*Projects
	*Frp

	// Kernel is the kernel store the records live in.
	Kernel *wbstore.Store
	// Cipher is the master key of the test database.
	Cipher *crypto.Cipher

	mu          sync.Mutex
	keys        map[string]*model.SSHKey
	cloudflare  model.CloudflareConfig
	hostActions model.HostActionsPrefs
}

// Open creates the records in a temporary database closed at the end of the test.
func Open(t testing.TB) *Records {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	return OpenAt(t, filepath.Join(dir, "deploy.db"), cip)
}

// OpenE is OpenAt shaped like the flagship store.Open (tests check the error).
func OpenE(t testing.TB, dbPath string, cip *crypto.Cipher) (*Records, error) {
	return OpenAt(t, dbPath, cip), nil
}

// OpenAt creates the records in dbPath with cipher.
func OpenAt(t testing.TB, dbPath string, cip *crypto.Cipher) *Records {
	t.Helper()
	wb, err := wbstore.Open(dbPath, cip)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	// Like the flagship: one connection, so hooks running inside a query would deadlock.
	wb.DB().SetMaxOpenConns(1)
	for _, m := range []struct {
		id string
		fn func() error
	}{
		{"projects", func() error { return wb.MigrateModule("projects", projects.Migrations()) }},
		{"deploy", func() error { return wb.MigrateModule("deploy", deploystore.Migrations()) }},
		{"frp", func() error { return wb.MigrateModule("frp", modfrp.Migrations()) }},
		{"local", func() error { return wb.MigrateModule("local", localsvc.Migrations()) }},
	} {
		if err := m.fn(); err != nil {
			t.Fatalf("migrate %s: %v", m.id, err)
		}
	}
	if err := deploystore.SeedBuiltinInitScripts(wb.DB()); err != nil {
		t.Fatal(err)
	}
	r := &Records{
		Kernel:      wb,
		Cipher:      cip,
		keys:        map[string]*model.SSHKey{},
		hostActions: model.DefaultHostActionsPrefs(),
	}
	ps := projects.NewStore(wb)
	fs := modfrp.NewStore(wb)
	ds := deploystore.NewStore(wb, deploystore.Hooks{
		GetProject:    ps.GetProject,
		OnHostDeleted: fs.DeleteFrpByHost,
		ManagedKey: func(id string) (deploystore.ManagedKey, bool) {
			k, err := r.GetSSHKey(id)
			if err != nil {
				return deploystore.ManagedKey{}, false
			}
			return deploystore.ManagedKey{Name: k.Name, PrivateKey: k.PrivateKey, Passphrase: k.Passphrase}, true
		},
	})
	fs.HostName = func(hostID string) string {
		if h, err := ds.GetHost(hostID); err == nil {
			return h.Name
		}
		return ""
	}
	r.Deploy, r.Projects, r.Frp = ds, ps, fs
	return r
}

// LocalServices returns the local services store in the same database.
func (r *Records) LocalServices() *localsvc.Store { return localsvc.NewStore(r.Kernel) }

// Close is a no-op (the database closes with the test).
func (r *Records) Close() error { return nil }

// ---- SSH key vault (flagship preferences in the product)

func fingerprint(pemText, passphrase string) (string, error) {
	pemText = strings.TrimSpace(pemText)
	if pemText == "" {
		return "", errors.New("请粘贴 SSH 私钥内容（PEM 格式）")
	}
	signer, err := ssh.ParsePrivateKey([]byte(pemText))
	if err != nil {
		var missing *ssh.PassphraseMissingError
		if !errors.As(err, &missing) {
			return "", fmt.Errorf("无法解析 SSH 私钥: %w", err)
		}
		if passphrase == "" {
			return "", errors.New("该私钥已加密，请填写私钥口令")
		}
		if signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(pemText), []byte(passphrase)); err != nil {
			return "", fmt.Errorf("私钥口令错误或私钥格式无效: %w", err)
		}
	}
	return ssh.FingerprintSHA256(signer.PublicKey()), nil
}

func (r *Records) ListSSHKeys() ([]model.SSHKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]model.SSHKey, 0, len(r.keys))
	for _, k := range r.keys {
		out = append(out, *k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (r *Records) GetSSHKey(id string) (*model.SSHKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.keys[id]
	if !ok {
		return nil, model.ErrNotFound
	}
	cp := *k
	return &cp, nil
}

func (r *Records) CreateSSHKey(in model.SSHKeyInput) (*model.SSHKey, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, errors.New("请填写密钥名称")
	}
	fp, err := fingerprint(in.PrivateKey, in.Passphrase)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	k := &model.SSHKey{ID: uuid.NewString(), Name: name, Fingerprint: fp, CreatedAt: now, UpdatedAt: now,
		PrivateKey: strings.TrimSpace(in.PrivateKey), Passphrase: in.Passphrase}
	k.HasPrivateKey, k.HasPassphrase = k.PrivateKey != "", k.Passphrase != ""
	r.mu.Lock()
	r.keys[k.ID] = k
	r.mu.Unlock()
	return r.GetSSHKey(k.ID)
}

func (r *Records) UpdateSSHKey(id string, in model.SSHKeyInput) (*model.SSHKey, error) {
	cur, err := r.GetSSHKey(id)
	if err != nil {
		return nil, err
	}
	if n := strings.TrimSpace(in.Name); n != "" {
		cur.Name = n
	}
	if p := strings.TrimSpace(in.PrivateKey); p != "" {
		cur.PrivateKey = p
	}
	if in.Passphrase != "" {
		cur.Passphrase = in.Passphrase
	} else if in.ClearPassphrase {
		cur.Passphrase = ""
	}
	if cur.PrivateKey != "" {
		if cur.Fingerprint, err = fingerprint(cur.PrivateKey, cur.Passphrase); err != nil {
			return nil, err
		}
	}
	cur.HasPrivateKey, cur.HasPassphrase = cur.PrivateKey != "", cur.Passphrase != ""
	cur.UpdatedAt = time.Now().UTC()
	r.mu.Lock()
	r.keys[id] = cur
	r.mu.Unlock()
	return r.GetSSHKey(id)
}

func (r *Records) DeleteSSHKey(id string) error {
	hosts, err := r.Deploy.ListHosts()
	if err != nil {
		return err
	}
	var usedBy []string
	for _, h := range hosts {
		if h.SSHKeyID == id && h.AuthType == "managed_key" {
			usedBy = append(usedBy, h.Name)
		}
	}
	if len(usedBy) > 0 {
		return fmt.Errorf("无法删除：以下机器正在使用该托管密钥（%s），请先更改它们的认证方式", strings.Join(usedBy, "、"))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.keys[id]; !ok {
		return model.ErrNotFound
	}
	delete(r.keys, id)
	return nil
}

// ---- Cloudflare and host quick-action settings (flagship preferences in the product)

func (r *Records) GetCloudflareConfig() (*model.CloudflareConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := r.cloudflare
	return &cp, nil
}

func (r *Records) SaveCloudflareConfig(in model.CloudflareConfigInput) (*model.CloudflareConfig, error) {
	r.mu.Lock()
	token := r.cloudflare.APIToken
	if in.ClearToken {
		token = ""
	} else if t := strings.TrimSpace(in.APIToken); t != "" {
		token = t
	}
	masked := ""
	if token != "" {
		masked = "****"
	}
	r.cloudflare = model.CloudflareConfig{Configured: token != "", TokenMasked: masked, APIToken: token,
		DefaultZoneID: strings.TrimSpace(in.DefaultZoneID), DefaultZoneName: strings.TrimSpace(in.DefaultZoneName), DefaultProxied: in.DefaultProxied}
	r.mu.Unlock()
	return r.GetCloudflareConfig()
}

func (r *Records) GetHostActionsSettings() (*model.HostActionsSettings, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	states := map[string]bool{}
	return &model.HostActionsSettings{Prefs: r.hostActions, ConnectorStates: states,
		EffectiveExtensions: model.ResolveHostExtensionVisibility(r.hostActions, states)}, nil
}

func (r *Records) SaveHostActionsPrefs(in model.HostActionsPrefs) (model.HostActionsPrefs, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hostActions = model.NormalizeHostActionsPrefs(in)
	return r.hostActions, nil
}

var _ records.Records = (*Records)(nil)

// ProjectRef implements localsvc.DeploymentLinks (with the deploy store's deployment setters).
func (r *Records) ProjectRef(projectID string) (*model.ProjectRef, error) {
	p, err := r.GetProject(projectID)
	if err != nil {
		return nil, err
	}
	return &model.ProjectRef{ID: p.ID, Name: p.Name, DefaultEnvVars: p.DefaultEnvVars}, nil
}
