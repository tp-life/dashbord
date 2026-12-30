// 旗舰整机备份提交保护。内核 v0.6.1 会跳过导出失败的适配器，因此先逐模块取得本轮记录，
// 再让内核读取只属于该请求的快照。上传前确认每个入选适配器已交付，空模块也必须明确应答。
package syncer

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"dashbord/internal/store"
	wb "github.com/tp-life/workbench/syncer"
)

var errArchiveChanged = errors.New("备份期间模块或同步设置已变化，请重新备份")
var errArchiveIncomplete = errors.New("整机备份未收齐所有模块，已停止上传")

// deviceArchivePolicy 是可选的本机整机备份选择协议。未实现的模块仍强制参与。
// 只有所有者明确返回 false 且无错误时才排除，不能靠空记录、实时同步开关或错误文本猜测。
type deviceArchivePolicy interface {
	IncludeInDeviceBackupV1(context.Context) (bool, error)
}

// archiveReceipt 只在本进程记住已发布对象的内容指纹，不保存可恢复正文、口令或连接配置。
type archiveReceipt struct {
	key         string
	sealed      [32]byte
	manifest    archiveManifest
	content     string
	catalog     uint64
	credentials bool
	device      string
	name        string
	epoch       int
}

// archiveBatch 持有单轮导出和提交回执。调用结束即释放，不用于实时同步、模块时间点或恢复。
type archiveBatch struct {
	engine    *Engine
	cfg       store.SyncSettings
	catalog   uint64
	opts      wb.ExportOpts
	adapters  map[string]wb.Adapter
	records   map[string][]wb.ChangeRecord
	manifest  archiveManifest
	mu        sync.Mutex
	delivered map[string]bool
	failed    bool
}

// GetSyncSettings 无参数，向临时内核返回本轮设备配置副本，无错误。不得在导出后改用另一台设备的授权。
func (b *archiveBatch) GetSyncSettings() (store.SyncSettings, error) { return b.cfg.Clone(), nil }

// SaveSyncSettings 接收 next（SyncSettings，内核已验证的密钥代次），返回确认结果或并发变更错误。
// 内核可能忽略保存失败，必须同时记下失败状态阻止随后的上传。该回调只在导出前的密钥校验阶段执行。
func (b *archiveBatch) SaveSyncSettings(next store.SyncSettings) (store.SyncSettings, error) {
	updated, err := b.engine.st.ConfirmBackupEpoch(b.cfg, next.KeyEpoch)
	if err != nil {
		b.mu.Lock()
		b.failed = true
		b.mu.Unlock()
		return store.SyncSettings{}, errArchiveChanged
	}
	b.cfg = updated
	return updated, nil
}

// validate 接收 ctx（取消上下文）和 complete（是否必须全部交付），返回配置、注册表、交付或取消错误。
// 持锁期间不访问网络，故普通同步无需等待整机上传。注册版本也能识别同名模块被替换的情况。
func (b *archiveBatch) validate(ctx context.Context, complete bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := b.engine.st.GetSyncSettings()
	if err != nil || !reflect.DeepEqual(current, b.cfg) {
		return errArchiveChanged
	}
	b.engine.mu.RLock()
	same := b.engine.catalogVersion == b.catalog
	b.engine.mu.RUnlock()
	if !same {
		return errArchiveChanged
	}
	// 独立授权可能在业务导出或远端读取期间变动。用记录集合的键区分「排除」与「已选但为空」，
	// 两个方向的变更都废弃本轮结果。调用所有者时不持有注册表锁或交付锁。
	for id, ad := range b.adapters {
		if policy, ok := ad.(deviceArchivePolicy); ok {
			_, selected := b.records[id]
			include, err := policy.IncludeInDeviceBackupV1(ctx)
			if err != nil || include != selected {
				return errArchiveChanged
			}
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failed || len(b.records) == 0 || complete && len(b.delivered) != len(b.records) {
		return errArchiveIncomplete
	}
	return nil
}

// prepareDeviceArchive 接收 ctx（本次备份上下文），返回已完整导出的模块集合或取消、配置、模块错误。
// 全量备份覆盖所有未明确排除的注册模块，与实时同步集合独立。模块之间不共享私有归档上下文。
func (e *Engine) prepareDeviceArchive(ctx context.Context) (*archiveBatch, error) {
	cfg, err := e.st.GetSyncSettings()
	if err != nil {
		return nil, err
	}
	if !validPeerID(cfg.DeviceID) {
		return nil, errArchiveChanged
	}
	batch := &archiveBatch{
		engine: e, cfg: cfg,
		opts:      wb.ExportOpts{DeviceID: cfg.DeviceID, DeviceName: cfg.DeviceName, IncludeCredentials: cfg.SyncCredentials},
		records:   make(map[string][]wb.ChangeRecord),
		delivered: make(map[string]bool),
	}
	e.mu.RLock()
	batch.catalog = e.catalogVersion
	ids := make([]string, 0, len(e.registered))
	adapters := make(map[string]wb.Adapter, len(e.registered))
	for id, ad := range e.registered {
		ids = append(ids, id)
		adapters[id] = ad
	}
	e.mu.RUnlock()
	batch.adapters = adapters
	sort.Strings(ids)
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ad := adapters[id]
		if !validPeerID(id) || ad.Module() != id {
			return nil, errArchiveChanged
		}
		if policy, ok := ad.(deviceArchivePolicy); ok {
			include, err := policy.IncludeInDeviceBackupV1(ctx)
			if err != nil {
				return nil, fmt.Errorf("模块 %s 无法确认备份范围，已停止整机备份", id)
			}
			if !include {
				continue
			}
		}
		local := ctx
		if p, ok := ad.(archivePreparer); ok {
			local, err = e.prepareArchive(ctx, p, batch.opts, "full_backup")
			if err != nil {
				return nil, fmt.Errorf("模块 %s 归档准备失败，已停止整机备份", id)
			}
		}
		records, err := ad.ExportAll(local, batch.opts)
		if err != nil {
			return nil, fmt.Errorf("模块 %s 导出失败，已停止整机备份", id)
		}
		batch.records[id] = records
	}
	if err := batch.validate(ctx, false); err != nil {
		return nil, err
	}
	// 与内核生成整机对象时使用同一 JSON 编码。按原始字节固定大整数、空集合和记录顺序，
	// 避免通用 JSON 数字转换抹去差异。这里不保存第二份明文，只有固定长度的核对值。
	raw, err := json.Marshal(batch.records)
	if err != nil {
		return nil, errArchiveIncomplete
	}
	batch.manifest = sha256.Sum256(raw)
	return batch, nil
}

// archiveDelivery 仅用于临时内核的整机导出，其他方法不会被调用。原适配器仍直接注册到常驻引擎，
// 保留其冲突决议、部分删除防护及其他可选能力。
type archiveDelivery struct {
	wb.Adapter
	id    string
	batch *archiveBatch
}

// Module 无参数，返回预检时固定的模块名，无错误。防止提供者在两次调用间变更标识。
func (a archiveDelivery) Module() string { return a.id }

// ExportAll 接收 ctx（备份上下文）和 opts（导出策略），返回本次记录或交付错误。
// 禁止二次访问业务库，避免同一份归档在预检和上传之间读到不同版本。
func (a archiveDelivery) ExportAll(ctx context.Context, opts wb.ExportOpts) ([]wb.ChangeRecord, error) {
	b := a.batch
	b.mu.Lock()
	defer b.mu.Unlock()
	rows, ok := b.records[a.id]
	if !ok || b.delivered[a.id] || opts != b.opts || ctx.Err() != nil {
		b.failed = true
		return nil, errArchiveIncomplete
	}
	b.delivered[a.id] = true
	return rows, nil
}

// archiveManifest 是当前协议中 modules 字段的本机比较值，不增加远端字段，也不代替内核的认证。
type archiveManifest [sha256.Size]byte

// UnmarshalJSON 接收 raw（原始 JSON 字段），直接计算比较值，成功返回 nil。
// 解码器已检查 JSON 结构，缺失字段保留零值。避免展开全部附件和正文再生成第二份对象树。
func (m *archiveManifest) UnmarshalJSON(raw []byte) error {
	*m = sha256.Sum256(raw)
	return nil
}

// authenticate 接收 ctx、固定目标 be、逻辑路径 key 和归档密文 body，返回内核内容摘要或认证、策略、清单错误。
// 仅用内核公开接口验证当前远端元数据。即使内核改变了交付顺序或跳过了某模块，也不能发布缺少该模块的密文。
func (b *archiveBatch) authenticate(ctx context.Context, be wb.Backend, key string, body []byte) (string, error) {
	raw, err := be.Get(ctx, "meta.json")
	if err != nil {
		return "", err
	}
	var meta wb.MetaFile
	if json.Unmarshal(raw, &meta) != nil || meta.KeyEpoch != b.cfg.KeyEpoch {
		return "", errArchiveChanged
	}
	secret, err := wb.VerifyMeta(meta, b.cfg.Passphrase)
	if err != nil {
		return "", err
	}
	plain, err := wb.Open(secret, key, body)
	if err != nil {
		return "", errors.New("无法确认整机备份，请检查远端密钥和存储目标")
	}
	var header struct {
		Version     int             `json:"version"`
		DeviceID    string          `json:"device_id"`
		Name        string          `json:"device_name"`
		Created     time.Time       `json:"created_at"`
		Credentials *bool           `json:"include_credentials"`
		Modules     archiveManifest `json:"modules"`
		Hash        string          `json:"content_hash"`
	}
	if json.Unmarshal(plain, &header) != nil || header.Version != wb.ProtocolVersion || header.Created.IsZero() ||
		header.DeviceID != b.opts.DeviceID || header.Name != b.opts.DeviceName ||
		header.Credentials == nil || *header.Credentials != b.opts.IncludeCredentials ||
		header.Modules != b.manifest || header.Hash == "" ||
		key != "backups/"+header.DeviceID+"/"+header.Created.UTC().Format(restoreStamp)+"_full.enc" {
		return "", errArchiveIncomplete
	}
	return header.Hash, nil
}

// archiveBackend 将发布和配额清理绑定到同一物理后端。临时内核只负责协议封装和保留策略。
type archiveBackend struct {
	wb.Backend
	batch   *archiveBatch
	receipt archiveReceipt
}

// Put 接收 ctx、逻辑路径 key、密文 body 和 MIME 类型，返回核对或写入错误。
// 首次初始化元数据早于导出交付。只有整机对象必须持有全体回执，且设备与逻辑路径必须一致。
func (a *archiveBackend) Put(ctx context.Context, key string, body []byte, mime string) error {
	backup := strings.HasPrefix(key, "backups/"+a.batch.opts.DeviceID+"/") && strings.HasSuffix(key, "_full.enc")
	if !backup && key != "meta.json" {
		return errArchiveIncomplete
	}
	if err := a.batch.validate(ctx, backup); err != nil {
		return err
	}
	var digest string
	if backup {
		var err error
		digest, err = a.batch.authenticate(ctx, a.Backend, key, body)
		if err != nil {
			return err
		}
		// 远端读取和解封可能耗时。最后一次复核必须放在二者之后、发送请求之前。
		if err := a.batch.validate(ctx, true); err != nil {
			return err
		}
	}
	if err := a.Backend.Put(ctx, key, body, mime); err != nil {
		return err
	}
	if backup {
		a.receipt = archiveReceipt{
			key: key, sealed: sha256.Sum256(body), content: digest, manifest: a.batch.manifest,
			catalog: a.batch.catalog, credentials: a.batch.opts.IncludeCredentials,
			device: a.batch.opts.DeviceID, name: a.batch.opts.DeviceName, epoch: a.batch.cfg.KeyEpoch,
		}
	}
	return nil
}

// Delete 接收 ctx（请求上下文）和 key（待清理对象），返回策略变更或后端错误。
// 配额回收也不能在凭据或存储目标切换后继续删除对象。
func (a *archiveBackend) Delete(ctx context.Context, key string) error {
	if err := a.batch.validate(ctx, false); err != nil {
		return err
	}
	return a.Backend.Delete(ctx, key)
}

// destination 无参数，返回锁定到本轮的后端或配置错误。版本化数据集保留新旧路径映射，
// 同时固定底层对象客户端，避免读取密钥后因配置切换而把密文写入另一桶。
func (b *archiveBatch) destination() (wb.Backend, error) {
	switch source := b.engine.BackendOverride.(type) {
	case *datasetBackend:
		physical := source.direct
		if physical == nil {
			be, err := newDatasetS3(b.cfg, &source.probe, b.engine.ProxyResolver)
			if err != nil {
				return nil, err
			}
			physical = be
		}
		// 配额清单、去重、发布及清理都从同一份名册取得目录。即使名册为空也不能回退到动态注册表。
		frozen := make(map[string]archivePreparer)
		for id, ad := range b.adapters {
			if p, ok := ad.(archivePreparer); ok {
				frozen[id] = p
			}
		}
		return &datasetBackend{engine: b.engine, direct: physical, frozenArchives: frozen}, nil
	case nil:
		return wb.NewS3Backend(b.cfg)
	default:
		return source, nil
	}
}

// duplicate 接收 ctx（取消上下文）、be（本轮后端）和 last（上次成功回执）。
// 返回是否可复用或错误。只有内容一致、原对象仍存在且能用当前口令认证时才跳过。
// 新对象可能已经被删除或同名替换，不能只凭常驻引擎在上一次上传时缓存的明文摘要跳过备份。
func (b *archiveBatch) duplicate(ctx context.Context, be wb.Backend, last archiveReceipt) (bool, error) {
	if last.key == "" || last.content == "" || last.catalog != b.catalog || last.credentials != b.opts.IncludeCredentials ||
		last.device != b.opts.DeviceID || last.name != b.opts.DeviceName || last.epoch != b.cfg.KeyEpoch {
		return false, nil
	}
	if b.manifest != last.manifest {
		return false, nil
	}
	// 恢复允许按逻辑键查找旧目录，去重只认当前目录的原件。即便旧目录仍留有同一份密文，
	// 也必须在当前目录补齐，确保旧版清理不会使新版备份消失。认证仍使用原逻辑键。
	reader, path := be, last.key
	if dataset, ok := be.(*datasetBackend); ok {
		reader = dataset.direct
		path, _ = dataset.target(last.key)
	}
	raw, err := reader.Get(ctx, path)
	if errors.Is(err, wb.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if sha256.Sum256(raw) != last.sealed {
		return false, nil
	}
	digest, err := b.authenticate(ctx, be, last.key, raw)
	if err != nil {
		return false, err
	}
	if digest != last.content {
		return false, errArchiveIncomplete
	}
	if err := b.validate(ctx, false); err != nil {
		return false, err
	}
	return true, nil
}

// CreateDeviceBackup 接收 ctx（调用上下文）和 force（是否绕过去重），返回内核兼容摘要或准备、并发、提交错误。
// 请求互斥只作用于整机备份，不持有业务事务或注册表锁等待网络。失败保留上一轮成功回执，允许人工重试。
func (e *Engine) CreateDeviceBackup(ctx context.Context, force bool) (map[string]any, error) {
	if !e.backupMu.TryLock() {
		return nil, errors.New("整机备份正在进行，请稍后再试")
	}
	defer e.backupMu.Unlock()
	batch, err := e.prepareDeviceArchive(ctx)
	if err != nil {
		return nil, err
	}
	be, err := batch.destination()
	if err != nil {
		return nil, err
	}
	if !force {
		same, err := batch.duplicate(ctx, be, e.lastArchive)
		if err != nil {
			return nil, err
		}
		if same {
			return map[string]any{"skipped": true, "reason": "数据无变化，跳过重复备份", "content_hash": e.lastArchive.content}, nil
		}
	}

	// 临时引擎只调用内核备份协议，不启动计时器，也不能占用常驻账本的出站钩子。
	// 按请求重建可避免上一次备份的缓存绕过本轮校验，不需要临时替换线上同步适配器或对象后端。
	target := &archiveBackend{Backend: be, batch: batch}
	writer := wb.New(e.st.BackupLedger(), batch, "")
	defer writer.Close()
	writer.BackendOverride = target
	writer.NowFunc = e.NowFunc
	writer.KDFMinIters = e.KDFMinIters
	// 排除的模块不能注册为空快照，否则恢复端会把未备份的内容当成明确清空。
	// 原适配器名册仍完整保留，用于复核选择和定位已有归档。
	for id := range batch.records {
		writer.Register(archiveDelivery{Adapter: batch.adapters[id], id: id, batch: batch})
	}
	result, err := writer.CreateDeviceBackup(ctx, true)
	if err != nil {
		return nil, err
	}
	digest, _ := result["content_hash"].(string)
	if target.receipt.key == "" || result["key"] != target.receipt.key || digest == "" || digest != target.receipt.content {
		return nil, errArchiveIncomplete
	}
	e.lastArchive = target.receipt
	return result, nil
}
