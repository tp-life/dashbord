// Package deploytest 为部署测试提供独立数据库和最小项目投影。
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
	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"
	"golang.org/x/crypto/ssh"

	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	deploystore "dashbord/modules/deploy/store"
	"dashbord/modules/hostkit/model"
)

// Deploy 仅嵌入本模块仓储，不提供其他模块的测试替身。
type Deploy = deploystore.Store

// Records implements records.Records for tests.
type Records struct {
	*Deploy

	projects memProjects

	// Kernel is the kernel store the records live in.
	Kernel *wbstore.Store
	// Cipher is the master key of the test database.
	Cipher *crypto.Cipher

	mu          sync.Mutex
	keys        map[string]*model.SSHKey
	cloudflare  model.CloudflareConfig
	hostActions deploymodel.HostActionsPrefs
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
		{"deploy", func() error { return wb.MigrateModule("deploy", deploystore.Migrations()) }},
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
		hostActions: deploymodel.DefaultHostActionsPrefs(),
		projects:    memProjects{items: map[string]records.Project{}},
	}
	ds := deploystore.NewStore(wb, deploystore.Hooks{
		GetProject: r.GetProject,
        DeleteManagedKey:r.deleteManagedKey,
        // 接收 id（密钥标识），返回测试库是否存在该标识，无查询错误。与写入共用互斥锁，不读取密钥内容。
        ManagedKeyExists: func(id string)(bool,error){
            r.mu.Lock()
            defer r.mu.Unlock()
            _,ok:=r.keys[id]
            return ok,nil
        },
		ManagedKey: func(id string) (deploystore.ManagedKey, bool) {
			k, err := r.GetSSHKey(id)
			if err != nil {
				return deploystore.ManagedKey{}, false
			}
			return deploystore.ManagedKey{Name: k.Name, PrivateKey: k.PrivateKey, Passphrase: k.Passphrase}, true
		},
	})
	r.Deploy = ds
	return r
}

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

// deleteManagedKey 接收 id（密钥标识），仅删除测试库记录，缺失时返回错误。主机检查使用部署仓储的实际实现。
func (r *Records) deleteManagedKey(id string) error {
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

func (r *Records) GetHostActionsSettings() (*deploymodel.HostActionsSettings, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	states := map[string]bool{}
	return &deploymodel.HostActionsSettings{Prefs: r.hostActions, ConnectorStates: states,
		EffectiveExtensions: deploymodel.ResolveHostExtensionVisibility(r.hostActions, states)}, nil
}

func (r *Records) SaveHostActionsPrefs(in deploymodel.HostActionsPrefs) (deploymodel.HostActionsPrefs, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hostActions = deploymodel.NormalizeHostActionsPrefs(in)
	return r.hostActions, nil
}

var _ records.Records = (*Records)(nil)

// ProjectRef implements localsvc.DeploymentLinks (with the deploy store's deployment setters).
func (r *Records) ProjectRef(projectID string) (*deploymodel.ProjectRef, error) {
	p, err := r.GetProject(projectID)
	if err != nil {
		return nil, err
	}
	return &deploymodel.ProjectRef{ID: p.ID, Name: p.Name, DefaultEnvVars: p.DefaultEnvVars}, nil
}
