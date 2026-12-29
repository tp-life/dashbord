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
	"sort"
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
}

// UseDatasetBackend 在启动前装配原始对象后端 be，nil 表示使用当前宿主配置。无返回值，不在运行中切换。
func (e *Engine) UseDatasetBackend(be wb.Backend) {
	e.Engine.BackendOverride = &datasetBackend{engine: e, direct: be}
}

// open 无参返回本次操作的后端及配置读取错误。对象服务的权限与凭据处理沿用内核实现。
func (b *datasetBackend) open() (wb.Backend, error) {
	if b.direct != nil {
		return b.direct, nil
	}
	cfg, err := b.engine.st.GetSyncSettings()
	if err != nil {
		return nil, err
	}
	return wb.NewS3Backend(cfg)
}

// target 将逻辑路径 key（字符串）解析为物理路径及可选快照导出器。无错误返回。
// 整机备份也可能包含新实体，须一并隔离。其他业务模块、密钥元数据和已有文件通道原样透传。
func (b *datasetBackend) target(key string) (string, archivePreparer) {
	parts := strings.SplitN(key, "/", 4)
	b.engine.mu.RLock()
	defer b.engine.mu.RUnlock()
	if len(b.engine.archives) > 0 && strings.HasPrefix(key, "backups/") {
		return datasetRoot + key, nil
	}
	if len(parts) >= 2 && parts[0] == "sync" {
		if p := b.engine.archives[parts[1]]; p != nil {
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
	be, err := b.open()
	if err != nil {
		return nil, err
	}
	items, err := be.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	physical, _ := b.target(prefix)
	if prefix != "" && (physical != prefix || prefix == "sync/") {
		other, err := be.List(ctx, datasetRoot+prefix)
		if err != nil {
			return nil, err
		}
		items = append(items, other...)
	}
	// 只对同一个逻辑对象做一次合并，碰到同秒快照优先使用新版。底层列表本身没有稳定顺序要求。
	out := make([]wb.ObjectInfo, 0, len(items))
	latest := map[string]int{}
	for _, item := range items {
		logical, newer := strings.CutPrefix(item.Key, datasetRoot)
		if i, ok := latest[logical]; ok {
			if newer {
				item.Key = logical
				out[i] = item
			}
			continue
		}
		item.Key = logical
		latest[logical] = len(out)
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// Head 查询 key（逻辑路径）在新旧命名空间的状态。ctx 控制取消，返回逻辑对象信息和访问错误。
// 仅明确的不存在才回退，网络、权限或校验错误不能被旧对象掩盖。
func (b *datasetBackend) Head(ctx context.Context, key string) (wb.ObjectInfo, error) {
	be, err := b.open()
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

// Get 用 ctx 和逻辑 key 读取密文，返回字节或底层错误。只有恢复意图可读取独立的完整快照。
// 新版快照的原件丢失必须显式报错，不能回退到精简记录并宣称还原完成。
func (b *datasetBackend) Get(ctx context.Context, key string) ([]byte, error) {
	be, err := b.open()
	if err != nil {
		return nil, err
	}
	target, p := b.target(key)
	raw, err := be.Get(ctx, target)
	if err == nil && p != nil && ctx.Value(restoreIntent{}) == true {
		return be.Get(ctx, recoveryKey(key, raw))
	}
	if target != key && errors.Is(err, wb.ErrNotFound) {
		return be.Get(ctx, key)
	}
	return raw, err
}

// Put 将 body（密文）按 key 和 mime 写入当前版本，ctx 可取消，返回准备或上传错误。
// 发布顺序为完整恢复副本在前、可发现的实时快照在后，避免中断留下无法还原的时间点。
func (b *datasetBackend) Put(ctx context.Context, key string, body []byte, mime string) (writeErr error) {
	be, err := b.open()
	if err != nil {
		return err
	}
	target, p := b.target(key)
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
	be, err := b.open()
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
	ctx, err := e.archiveContext(ctx, "pre_restore_guard")
	if err != nil {
		return wb.RestoreResult{}, err
	}
	return e.Engine.RestoreModuleSnapshot(context.WithValue(ctx, restoreIntent{}, true), mod, key)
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
