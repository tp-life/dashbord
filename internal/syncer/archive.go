// 宿主给支持独立归档的适配器传递请求级用途。沿用内核的加密、配额和历史清单，带持久回执的恢复由宿主协调。
package syncer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tp-life/workbench/httpx"
	wb "github.com/tp-life/workbench/syncer"
)

// archivePreparer 在进入内核前校验并固定模块的归档内容。这个接口只存在于组装层，旧适配器无需改动。
type archivePreparer interface {
	wb.Adapter
	PrepareDeviceArchive(context.Context, wb.ExportOpts, string) (context.Context, error)
}

// Register 装配 ad（wb.Adapter，同步适配器）。无返回值或异常，重复注册时替换同名归档能力。
func (e *Engine) Register(ad wb.Adapter) {
	// 独立宿主可以只注册适配器。优先读取其自带的声明，避免机器通道等失去排序和刷新事件。
	if provider, ok := ad.(wb.MetaProvider); ok {
		meta := provider.SyncMeta()
		e.RegisterModule(ad, &meta, provider.SyncRefreshEvents())
		return
	}
	e.registerAdapter(ad)
}

// registerAdapter 接收 ad（已处理目录声明的内核适配器），无返回值或错误。
// 两条注册路径只执行一次底层注册，确保归档版本、恢复索引与内核指向相同的提供者。
func (e *Engine) registerAdapter(ad wb.Adapter) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.catalogVersion++
	e.registered[ad.Module()] = ad
	if p, ok := ad.(archivePreparer); ok {
		e.archives[ad.Module()] = p
		// 仅装配支持版本化数据集的适配器。端口捕获模块标识，注册期间不会访问网络。
		if c, ok := ad.(datasetPeerConsumer); ok {
			ch := peerChannel{e, ad.Module()}
			c.BindDatasetPeersV2(ch.publish, ch.inspect, ch.idle)
		}
	} else {
		delete(e.archives, ad.Module())
	}
	e.Engine.Register(ad)
}

// prepareArchive 使用 ctx、p（模块导出器）、opts（设备策略）和 purpose（用途）准备单次归档。
// 返回新上下文或错误。可选能力只提供缺项数量，宿主事件不带文件名、私密标题和原件路径。
func (e *Engine) prepareArchive(ctx context.Context, p archivePreparer, opts wb.ExportOpts, purpose string) (context.Context, error) {
	prepared, err := p.PrepareDeviceArchive(ctx, opts, purpose)
	if err != nil {
		return nil, err
	}
	// 不能把无效上下文交给缺项统计或导出器，否则可能触发空指针或退回普通同步数据。
	if prepared == nil {
		return nil, errArchiveIncomplete
	}
	if source, ok := p.(interface{ ArchiveMissingCount(context.Context) int }); ok {
		if count := source.ArchiveMissingCount(prepared); count > 0 {
			e.notify(wb.Notice{Kind: wb.NoticeStatus, Severity: "warn", Summary: "模块归档存在缺项", Detail: fmt.Sprintf("%s 有 %d 项未纳入本次归档，请检查缺失原件", p.Module(), count)})
		}
	}
	return prepared, nil
}

// handleCreateArchive 接收 w（HTTP 响应）及 r（备份请求），返回值写入响应，参数或提交失败返回 400。
// 沿用两分钟的内核时限，并把完整导出、去重和提交纳入同一取消周期，避免 HTTP 绕开 Go 入口。
func (e *Engine) handleCreateArchive(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Force bool `json:"force"`
	}
	if r.Body != nil {
		// 分块传输可能没有长度。空请求沿用默认策略，限制整个请求大小并拒绝多段 JSON，
		// 避免只读取第一段后忽略后续矛盾的强制备份参数。
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<16))
		if err != nil || (len(bytes.TrimSpace(body)) != 0 && json.Unmarshal(body, &in) != nil) {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("备份参数无效"))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	result, err := e.CreateDeviceBackup(ctx, in.Force)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, result)
}

// RestoreDeviceBackup 从 key（string，远端路径）恢复 modules（[]string，用户选中模块）。
// ctx（context.Context）控制取消，返回逐模块统计或预检、恢复错误。
func (e *Engine) RestoreDeviceBackup(ctx context.Context, key string, modules []string) (map[string]wb.RestoreResult, error) {
	// 混合选择共享一份已解封的来源及一个本机保护副本。不能拆成多次下载，避免同名对象被替换。
	for _, id := range modules {
		if e.participant(id) != nil {
			return e.restoreRemote(ctx, restoreInput{Key: key, Modules: modules})
		}
	}
	ctx, err := e.restoreContext(ctx, key, modules)
	if err != nil {
		return nil, err
	}
	return e.Engine.RestoreDeviceBackup(ctx, key, modules)
}

// archiveRoute 给 next（http.Handler，内核路由）提供归档上下文，返回中间件。预检失败返回错误并停止写入。
func (e *Engine) archiveRoute(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 宿主可在同步路由前加前缀。统一处理尾部斜线，避免路由器规范化后绕过恢复保护。
		if r.Method == http.MethodPost {
			path := strings.TrimRight(r.URL.Path, "/")
			_, versioned := e.BackendOverride.(*datasetBackend)
			switch {
			case versioned && strings.HasSuffix(path, "/sync/test"):
				e.testUnsaved(w, r)
				return
			case strings.HasSuffix(path, "/sync/backups/restore"), strings.HasSuffix(path, "/sync/snapshots/restore"):
				e.handleGuardedRestore(w, r, strings.HasSuffix(path, "/sync/backups/restore"))
				return
			case strings.HasSuffix(path, "/sync/backups"):
				e.handleCreateArchive(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Start 无参启动宿主调度，无返回值。内核 v0.6.0 的内部定时器无法传递归档用途，故由宿主统一发起。
// 定时同步与备份串行，保留内核的变更防抖及互斥。失败在下一周期重试，关闭时取消在途请求。
func (e *Engine) Start() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stop != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.stop = cancel
	e.done = make(chan struct{})
	go e.runScheduled(ctx, e.done)
}

// runScheduled 使用 ctx（context.Context）管理生命周期，退出时关闭 done（chan struct{}）。无返回值。
// 一分钟检查一次配置，单次操作最多两分钟，备份失败保留上次成功时间，避免等到次日才重试。
func (e *Engine) runScheduled(ctx context.Context, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	var lastPull, lastBackup time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			cfg, err := e.st.GetSyncSettings()
			if err != nil || !cfg.Enabled || cfg.Endpoint == "" || cfg.Bucket == "" || cfg.AccessKey == "" || cfg.SecretKey == "" || cfg.Passphrase == "" {
				continue
			}
			if now.Sub(lastPull) >= time.Duration(cfg.IntervalMinutes)*time.Minute {
				op, cancel := context.WithTimeout(ctx, 2*time.Minute)
				_, _ = e.RunSync(op, nil)
				cancel()
				lastPull = now
			}
			if cfg.AutoBackupEnabled && now.Sub(lastBackup) >= 24*time.Hour {
				op, cancel := context.WithTimeout(ctx, 2*time.Minute)
				_, err := e.CreateDeviceBackup(op, false)
				cancel()
				if err == nil {
					lastBackup = now
				} else {
					e.notify(wb.Notice{Kind: wb.NoticeStatus, Severity: "error", Summary: "自动备份失败", Detail: err.Error()})
				}
			}
		}
	}
}

// Close 无参停止宿主调度和内核防抖，返回内核关闭错误。等待协程时释放互斥锁，避免与刷新通知互锁。
func (e *Engine) Close() error {
	e.mu.Lock()
	stop, done := e.stop, e.done
	e.mu.Unlock()
	if stop != nil {
		stop()
		<-done
	}
	return e.Engine.Close()
}
