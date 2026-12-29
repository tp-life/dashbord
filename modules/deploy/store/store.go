// Package deploystore holds the deploy module's records: managed hosts (and their machine-local key
// path overrides), artifacts, deployments, releases and init scripts.
//
// Multi-device sync (AGENTS.md 1.1): hosts, init scripts and host quick-action preferences sync in
// the "hosts" module through HostsAdapter (sync_adapter.go); remote deployments sync as "deployment"
// entities of the "projects" module (driven through this store by the projects adapter);
// host_local_overrides, artifacts, releases and probe/runtime columns are machine-local and excluded.
package deploystore

import (
	"database/sql"
	"errors"
	"sync"

	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/events"
	wbstore "github.com/tp-life/workbench/store"

	"dashbord/modules/deploy/contract"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/model"
)

// Sync module IDs the deploy records are recorded under.
const (
	SyncModHosts    = "hosts"
	SyncModProjects = "projects"
)

// ErrNotFound is shared with the flagship store (one error value for every host-domain lookup).
var ErrNotFound = model.ErrNotFound

// ManagedKey is a key from the SSH key vault (flagship preferences) that a host can use.
type ManagedKey struct {
	Name       string
	PrivateKey string
	Passphrase string
}

// Hooks connect the store to records it does not own. All of them are called with no query
// open: the flagship database has a single connection.
type Hooks struct {
	// ManagedKeyMu 由宿主在同库各入口之间共享。只协调本机绑定与删除，不同步、不写入备份。
	ManagedKeyMu *sync.Mutex
	// ManagedKeyExists 按 id（string）核对密钥是否存在，返回存在性或查询错误，不返回私钥。
	ManagedKeyExists func(id string)(bool,error)
	// DeleteManagedKey 按 id（string）删除已经核对过主机引用的密钥，返回密钥库事务或出站登记错误。
	DeleteManagedKey func(id string)error
	// GetProject resolves a deployment's project (modules/projects). Required for deployments.
	GetProject func(id string) (*Project, error)
	// ProjectSummary 接受项目标识（string），返回展示字段和查询错误，避免列表加载发布凭据。
	ProjectSummary func(id string) (*Project, error)
	// ManagedKey resolves a vault key by id; nil or ok=false leaves managed-key hosts without one.
	ManagedKey func(id string) (key ManagedKey, ok bool)
	// LocalSudoPassword returns the sudo password stored for this machine (local services settings).
	LocalSudoPassword func() string
	// OnHostDeleted cleans up other modules' records of a deleted host in-process (test fixtures);
	// hosts normally rely on Publish and contract.EventHostDeleted instead.
	OnHostDeleted func(hostID string)
	// Publish is the event sink for contract.EventHostDeleted (normally the host bus's Publish).
	Publish func(events.Event)
}

// Store is the deploy records store over the host kernel store.
type Store struct {
	wb     *wbstore.Store
	db     *sql.DB
	cipher *crypto.Cipher
	hooks  Hooks
}

// NewStore 接收 wb（内核存储）和 hooks（宿主端口），返回部署仓储。装配时不访问数据库，无错误。
func NewStore(wb *wbstore.Store, hooks Hooks) *Store {
	// 独立装配没有共享宿主时，同一仓储内仍须保护主机绑定和删除的先后顺序。
	if hooks.ManagedKeyMu==nil{hooks.ManagedKeyMu=&sync.Mutex{}}
	return &Store{wb: wb, db: wb.DB(), cipher: wb.Cipher(), hooks: hooks}
}

// WB returns the kernel store.
func (s *Store) WB() *wbstore.Store { return s.wb }

func (s *Store) recordSyncChange(mod, entityType, entityID string, deleted bool) {
	_ = s.wb.RecordSyncChange(mod, entityType, entityID, deleted)
}

func (s *Store) localHost() *Host {
	sudo := ""
	if s.hooks.LocalSudoPassword != nil {
		sudo = s.hooks.LocalSudoPassword()
	}
	return deploymodel.LocalHost(sudo)
}

// LocalHost returns the built-in deploy target for this machine.
func (s *Store) LocalHost() *Host { return s.localHost() }

func (s *Store) getProject(id string) (*Project, error) {
	if s.hooks.GetProject == nil {
		return nil, ErrNotFound
	}
	return s.hooks.GetProject(id)
}

func (s *Store) onHostDeleted(hostID string) {
	if s.hooks.OnHostDeleted != nil {
		s.hooks.OnHostDeleted(hostID)
	}
	if s.hooks.Publish != nil {
		s.hooks.Publish(events.Event{
			Type:    contract.EventHostDeleted,
			Source:  contract.ModuleID,
			Payload: contract.HostDeletedEvent{HostID: hostID},
		})
	}
}

// SetPublisher installs the event sink for contract.EventHostDeleted.
func (s *Store) SetPublisher(fn func(events.Event)) { s.hooks.Publish = fn }

// HasPublisher reports whether an event sink is installed.
func (s *Store) HasPublisher() bool { return s.hooks.Publish != nil }

func (s *Store) resolveManagedKey(h *Host) {
	if h == nil || h.SSHKeyID == "" || s.hooks.ManagedKey == nil {
		return
	}
	k, ok := s.hooks.ManagedKey(h.SSHKeyID)
	if !ok {
		return
	}
	h.SSHKeyName = k.Name
	if h.AuthType == "managed_key" && k.PrivateKey != "" {
		h.KeyContent = k.PrivateKey
		h.HasKeyContent = true
		h.ManagedKeyPassphrase = k.Passphrase
	}
}

// fillProject 按 d（*Deployment）关联标识补充展示字段，cache（map[string]*Project）仅在一次查询内使用。
// 返回是否解析成功，查询失败保留实例。只在独立测试宿主未提供摘要端口时使用旧读取函数。
func (s *Store) fillProject(d *Deployment, cache map[string]*Project) bool {
	p, ok := cache[d.ProjectID]
	if !ok {
		var err error
		if s.hooks.ProjectSummary != nil {
			p, err = s.hooks.ProjectSummary(d.ProjectID)
		} else {
			p, err = s.getProject(d.ProjectID)
		}
		if err != nil {
			p = nil
		}
		cache[d.ProjectID] = p
	}
	if p == nil {
		return false
	}
	d.ProjectName, d.ProjectSlug, d.ProjectServiceType = p.Name, p.Slug, p.ServiceType
	return true
}

type scanner interface {
	Scan(dest ...any) error
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

var _ = errors.New
