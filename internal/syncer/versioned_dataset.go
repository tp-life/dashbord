// 为声明新协议的适配器隔离远端命名空间。内核继续使用原模块名、游标、AAD 和同步账本。
// 旧日志和快照只读兼容，所有新写入均在旧客户端不会列举的前缀下，禁止降级回写。
package syncer

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"dashbord/internal/store"
	"github.com/tp-life/workbench/httpx"
	wb "github.com/tp-life/workbench/syncer"
)

const datasetRoot = "datasets/v2/"
const archiveRoot = "datasets/restore/v2/"

// restoreIntent 仅在用户明确执行恢复时设置。冷启动合并仍读取精简的同步快照。
type restoreIntent struct{}

// datasetBackend 是宿主对象命名空间适配器。测试可传入内存后端，生产通过配置构建内核的私有 S3 后端。
type datasetBackend struct {
	engine *Engine
	direct wb.Backend
	probe  logProbeCache
	// 非 nil 表示整机请求专属路由，空集合也有意义。写入与配额清理必须使用准备时同一套物理目录。
	frozenArchives map[string]archivePreparer
}

// UseDatasetBackend 在启动前装配原始对象后端 be，nil 表示使用当前宿主配置。无返回值，不在运行中切换。
func (e *Engine) UseDatasetBackend(be wb.Backend) {
	e.Engine.BackendOverride = &datasetBackend{engine: e, direct: be}
}

// open 接收 ctx（context.Context，可能携带恢复范围），返回本次操作的后端或配置、来源校验错误。对象服务的权限与凭据处理沿用内核实现。
func (b *datasetBackend) open(ctx context.Context) (wb.Backend, error) {
	if b.direct != nil {
		return b.direct, nil
	}
	cfg, err := b.engine.st.GetSyncSettings()
	if err != nil {
		return nil, err
	}
	// 每次打开原件、元数据和日志都使用刚刚校验的同一份配置，避免在恢复中途改读另一个存储桶。
	if g, _ := ctx.Value(restoreIntent{}).(*restoreGuard); g != nil && (g.local || !g.matchesSettings(cfg)) {
		return nil, errReviewChanged
	}
	return newDatasetS3(cfg, &b.probe, b.engine.ProxyResolver)
}

// target 将逻辑路径 key（字符串）解析为物理路径及可选快照导出器。无错误返回。
// 整机备份也可能包含新实体，须一并隔离。其他业务模块、密钥元数据和已有文件通道原样透传。
func (b *datasetBackend) target(key string) (string, archivePreparer) {
	parts := strings.SplitN(key, "/", 4)
	// 常驻引擎按实时注册表寻址。备份在最后一次校验后也不能被同名模块替换切换到旧端目录。
	archives := b.frozenArchives
	if archives == nil {
		b.engine.mu.RLock()
		defer b.engine.mu.RUnlock()
		archives = b.engine.archives
	}
	if len(archives) > 0 && strings.HasPrefix(key, "backups/") {
		return datasetRoot + key, nil
	}
	if len(parts) >= 2 && parts[0] == "sync" {
		if p := archives[parts[1]]; p != nil {
			if len(parts) == 4 && parts[2] == "snapshots" && parts[3] != "" {
				return datasetRoot + key, p
			}
			return datasetRoot + key, nil
		}
	}
	return key, nil
}

// List 合并 prefix（逻辑前缀）下的历史与新对象，ctx 用于取消。返回排序结果或任一列表错误。
// 整桶配额统计包含独立恢复原件，避免双计被重映射的文件。旧集合的物理对象永不由新协议 GC 删除。
func (b *datasetBackend) List(ctx context.Context, prefix string) ([]wb.ObjectInfo, error) {
	// 只有同一次恢复、同一模块的日志目录可以复用预检结果。空目录也是有效结果，不能在清理旧账本后重新联网。
	if g, _ := ctx.Value(restoreIntent{}).(*restoreGuard); g != nil {
		if rows, ok := g.logs[prefix]; ok {
			return rows, nil
		}
	}
	// 内核在拉取某模块之前列举该模块根目录。只拦截此范围，其他模块仍可同步，恢复页面仍能列出时间点。
	if id, ok := strings.CutPrefix(prefix, "sync/"); ok && strings.HasSuffix(id, "/") {
		id = strings.TrimSuffix(id, "/")
		if validPeerID(id) {
			if b.engine.duringRestore(id) {
				return nil, errors.New("该模块正在恢复")
			}
			if p := b.engine.participant(id); p != nil {
				if pending, _, err := p.PendingRestoreV1(ctx); err != nil || pending != "" {
					return nil, errRecoveryPaused
				}
			}
		}
	}
	be, err := b.open(ctx)
	if err != nil {
		return nil, err
	}
	items, err := be.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	// 空前缀用于配额与清理。普通逻辑视图会折叠同名文件，并让旧快照错误参与新版日志清理。
	if prefix == "" {
		return b.datasetInventory(items), nil
	}
	physical, _ := b.target(prefix)
	if physical != prefix || prefix == "sync/" {
		other, err := be.List(ctx, datasetRoot+prefix)
		if err != nil {
			return nil, err
		}
		items = append(items, other...)
	}
	// 增量日志必须在交换删除基线前完成唯一性核对，否则失败轮次也可能改写本机数据。
	out, err := mergeDatasetObjects(ctx, be, items, physical != prefix || prefix == "sync/")
	if err != nil {
		return nil, err
	}
	// 只有模块根目录代表内核开始拉取。备份、回执预检、恢复列表及日志目录读取无权合入基线。
	if id, ok := strings.CutPrefix(prefix, "sync/"); ok && strings.HasSuffix(id, "/") && ctx.Value(restoreIntent{}) == nil {
		if id = strings.TrimSuffix(id, "/"); validPeerID(id) {
			if err := b.reconcileBaselines(ctx, be, id); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// Head 查询 key（逻辑路径）在新旧命名空间的状态。ctx 控制取消，返回逻辑对象信息和访问错误。
// 仅明确的不存在才回退，网络、权限或校验错误不能被旧对象掩盖。
func (b *datasetBackend) Head(ctx context.Context, key string) (wb.ObjectInfo, error) {
	be, err := b.open(ctx)
	if err != nil {
		return wb.ObjectInfo{}, err
	}
	target, _ := b.target(key)
	info, err := be.Head(ctx, target)
	if target != key && errors.Is(err, wb.ErrNotFound) {
		return be.Head(ctx, key)
	}
	info.Key = key
	return info, err
}

// recoveryKey 用 key（时间点路径）与 live（已加密的实时快照）确定完整副本的位置，返回对象键，无错误。
// 内核快照名只有秒精度。相同时间点的另一次上传即使在最后一步中断，也不能替换当前可见快照的恢复数据。
func recoveryKey(key string, live []byte) string {
	return fmt.Sprintf("%s%s/%x", archiveRoot, key, sha256.Sum256(live))
}

// expectFirstEpoch 接收 g（*restoreGuard，本次内核恢复范围）和 raw（[]byte，内核即将验密的元数据）。
// 返回配置变化或元数据错误。只读一次本机设置，不持锁等待网络，也不自行保存未经验证的代次。
func (b *datasetBackend) expectFirstEpoch(g *restoreGuard, raw []byte) error {
	g.initEpoch = false
	cfg, err := b.engine.st.GetSyncSettings()
	if err != nil || !g.matchesSettings(cfg) {
		return errReviewChanged
	}
	if cfg.KeyEpoch != 0 {
		return nil
	}
	var meta wb.MetaFile
	if json.Unmarshal(raw, &meta) != nil || meta.KeyEpoch <= 0 {
		return errRestoreSource
	}
	// 新设备首次恢复时，内核在验密成功后、下载原件前保存这一代次。只预期这一项变化，
	// 不接受任意非零值。验密失败不会读取原件，写回失败或其他字段变化会在读取或保护现场前被拒绝。
	cfg.KeyEpoch = meta.KeyEpoch
	g.origin = store.RestoreOriginFor(cfg, false)
	return nil
}

// Get 用 ctx（context.Context，请求上下文）和逻辑 key（string）读取密文，返回字节或底层错误。只有恢复意图可读取独立的完整快照。
// 新版快照的原件丢失必须显式报错，不能回退到精简记录并宣称还原完成。
func (b *datasetBackend) Get(ctx context.Context, key string) ([]byte, error) {
	g, _ := ctx.Value(restoreIntent{}).(*restoreGuard)
	restore := g != nil && key == g.key
	raw, err := b.readObject(ctx, key, restore)
	if err == nil && g != nil && g.initEpoch && key == "meta.json" {
		if err := b.expectFirstEpoch(g, raw); err != nil {
			return nil, err
		}
	}
	// 内核取得恢复互斥后先读密钥元数据，再读取来源。只在完整来源可读时保护一次现场。
	// 任何保护错误都在来源交给内核前返回，因而不会调用所有者写入或推进基线。
	if err == nil && restore {
		if err = b.engine.saveGuard(ctx, g, raw); err != nil {
			return nil, err
		}
	}
	return raw, err
}

// readObject 接收 ctx、逻辑 key 和 restore（是否需要完整原件），返回来源密文或读取错误。
// 预览与执行共用相同回退规则。新版原件缺失不能改读精简快照，读取本身不会触发保护文件写入。
func (b *datasetBackend) readObject(ctx context.Context, key string, restore bool) ([]byte, error) {
	be, err := b.open(ctx)
	if err != nil {
		return nil, err
	}
	target, p := b.target(key)
	raw, err := be.Get(ctx, target)

	if err == nil && p != nil && restore {
		raw, err = be.Get(ctx, recoveryKey(key, raw))
	} else if target != key && errors.Is(err, wb.ErrNotFound) {
		raw, err = be.Get(ctx, key)
	}
	return raw, err
}

// Put 将 body（密文）按 key 和 mime 写入当前版本，ctx 可取消，返回准备或上传错误。
// 发布顺序为完整恢复副本在前、可发现的实时快照在后，避免中断留下无法还原的时间点。
func (b *datasetBackend) Put(ctx context.Context, key string, body []byte, mime string) (writeErr error) {
	be, err := b.open(ctx)
	if err != nil {
		return err
	}
	target, p := b.target(key)
	if target != key {
		if _, isLog, parseErr := parseLogPosition(key); parseErr != nil {
			return parseErr
		} else if isLog {
			// 日志只允许在空位发布，不能落入下方快照和回执使用的普通覆盖路径。
			return publishLog(ctx, be, key, target, body, mime)
		}
	}
	if p != nil {
		// 内核将定时快照视作可选优化，单独发布失败事件，避免同步成功掩盖恢复时间点未创建。
		defer func() {
			if writeErr != nil && ctx.Err() == nil {
				b.engine.notify(wb.Notice{Kind: wb.NoticeStatus, Severity: "warn", Summary: "模块恢复时间点创建失败", Detail: writeErr.Error()})
			}
		}()
		full, err := b.snapshot(ctx, be, key, body, p)
		if err != nil {
			return err
		}
		if err = be.Put(ctx, recoveryKey(key, body), full, mime); err != nil {
			return err
		}
	}
	return be.Put(ctx, target, body, mime)
}

// snapshot 给原始模块快照 body（密文）补充 p 提供的完整归档。be 为当前后端，key 为逻辑路径，ctx 控制取消。
// 返回按同一逻辑 AAD 封装的独立恢复密文或预检错误。使用内核公开验密和封装函数，绝不把原件放到冷启动流。
func (b *datasetBackend) snapshot(ctx context.Context, be wb.Backend, key string, body []byte, p archivePreparer) ([]byte, error) {
	cfg, err := b.engine.st.GetSyncSettings()
	if err != nil {
		return nil, err
	}
	raw, err := be.Get(ctx, "meta.json")
	if err != nil {
		return nil, err
	}
	var meta wb.MetaFile
	if err = json.Unmarshal(raw, &meta); err != nil {
		return nil, err
	}
	secret, err := wb.VerifyMeta(meta, cfg.Passphrase)
	if err != nil {
		return nil, err
	}
	plain, err := wb.Open(secret, key, body)
	if err != nil {
		return nil, err
	}
	var snap wb.ModuleSnapshot
	if err = json.Unmarshal(plain, &snap); err != nil {
		return nil, err
	}
	opts := wb.ExportOpts{DeviceID: snap.DeviceID, DeviceName: snap.DeviceName, IncludeCredentials: cfg.SyncCredentials}
	ctx, err = b.engine.prepareArchive(ctx, p, opts, "module_snapshot")
	if err != nil {
		return nil, err
	}
	snap.Entities, err = p.ExportAll(ctx, opts)
	if err != nil {
		return nil, err
	}
	plain, err = json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	return wb.Seal(secret, key, plain)
}

// Delete 按 ctx、逻辑 key 删除新版对象及同一时间点的恢复副本，返回底层错误。旧通道历史只读保留。
func (b *datasetBackend) Delete(ctx context.Context, key string) error {
	be, err := b.open(ctx)
	if err != nil {
		return err
	}
	target, p := b.target(key)
	// 只移除与当前可见快照对应的副本，其他设备并行上传的未发布对象不得被误删。
	var recovery string
	if p != nil {
		live, readErr := be.Get(ctx, target)
		if errors.Is(readErr, wb.ErrNotFound) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
		recovery = recoveryKey(key, live)
	}
	if err = be.Delete(ctx, target); err != nil && !errors.Is(err, wb.ErrNotFound) {
		return err
	}
	if p != nil {
		if err = be.Delete(ctx, recovery); err != nil && !errors.Is(err, wb.ErrNotFound) {
			return err
		}
	}
	return nil
}

// RestoreModuleSnapshot 按 mod、key（模块与时间点）执行手动恢复。ctx 用于取消，返回恢复统计或预检、下载错误。
func (e *Engine) RestoreModuleSnapshot(ctx context.Context, mod, key string) (wb.RestoreResult, error) {
	if e.participant(mod) != nil {
		results, err := e.restoreRemote(ctx, restoreInput{Key: key, Module: mod})
		return results[mod], err
	}
	ctx, err := e.restoreContext(ctx, key, []string{mod})
	if err != nil {
		return wb.RestoreResult{}, err
	}
	return e.Engine.RestoreModuleSnapshot(ctx, mod, key)
}

// testUnsaved 对 r 中尚未保存的连接配置执行内核探测，向 w 返回结果，无返回值。
// 配置探测不能使用已保存的对象路由，否则用户修改地址后仍会测试旧桶。独立实例不会启动后台任务。
func (e *Engine) testUnsaved(w http.ResponseWriter, r *http.Request) {
	var override *store.SyncSettings
	if r.Body != nil && r.ContentLength != 0 {
		var in json.RawMessage
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			httpx.WriteErr(w, 400, err)
			return
		}
		cfg, err := store.DecodeSyncSettings(in, store.SyncSettings{})
		if err != nil {
			httpx.WriteErr(w, 400, err)
			return
		}
		override = &cfg
	}
	probe := wb.New(e.st.SyncTables, flagshipSettings{e.st}, "")
	defer probe.Close()
	res, err := probe.TestConnection(r.Context(), override)
	if err != nil {
		httpx.WriteErr(w, 400, fmt.Errorf("同步连接检查失败: %w", err))
		return
	}
	httpx.WriteJSON(w, 200, res)
}
