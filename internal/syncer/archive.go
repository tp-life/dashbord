// 宿主给支持独立归档的适配器传递请求级用途。沿用内核的加密、配额、历史清单和恢复互斥。
package syncer

import (
	"context"
	"fmt"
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
	e.mu.Lock()
	defer e.mu.Unlock()
	if p, ok := ad.(archivePreparer); ok {
		e.archives[ad.Module()] = p
	} else {
		delete(e.archives, ad.Module())
	}
	e.Engine.Register(ad)
}

// archiveContext 将 ctx（context.Context）绑定到 purpose（string，整机备份或恢复前保护）。
// 返回仅供这次归档使用的上下文。预检失败直接中止，避免内核按旧策略跳过导出失败的模块。
func (e *Engine) archiveContext(ctx context.Context, purpose string) (context.Context, error) {
	cfg, err := e.st.GetSyncSettings()
	if err != nil {
		return nil, err
	}
	opts := wb.ExportOpts{IncludeCredentials: cfg.SyncCredentials, DeviceID: cfg.DeviceID, DeviceName: cfg.DeviceName}
	e.mu.RLock()
	providers := make([]archivePreparer, 0, len(e.archives))
	for _, p := range e.archives {
		providers = append(providers, p)
	}
	e.mu.RUnlock()
	// 预检可能需要读取大文件，拷贝注册表后立即放锁，避免长时间阻塞通知和关闭。
	for _, p := range providers {
		ctx, err = e.prepareArchive(ctx, p, opts, purpose)
		if err != nil {
			return nil, err
		}
	}
	return ctx, nil
}

// prepareArchive 使用 ctx、p（模块导出器）、opts（设备策略）和 purpose（用途）准备单次归档。
// 返回新上下文或错误。可选能力只提供缺项数量，宿主事件不带文件名、私密标题和原件路径。
func (e *Engine) prepareArchive(ctx context.Context, p archivePreparer, opts wb.ExportOpts, purpose string) (context.Context, error) {
	prepared, err := p.PrepareDeviceArchive(ctx, opts, purpose)
	if err != nil {
		return nil, err
	}
	if source, ok := p.(interface{ ArchiveMissingCount(context.Context) int }); ok {
		if count := source.ArchiveMissingCount(prepared); count > 0 {
			e.notify(wb.Notice{Kind: wb.NoticeStatus, Severity: "warn", Summary: "模块归档存在缺项", Detail: fmt.Sprintf("%s 有 %d 项未纳入本次归档，请检查缺失原件", p.Module(), count)})
		}
	}
	return prepared, nil
}

// CreateDeviceBackup 按 ctx（context.Context）和 force（bool，是否忽略去重）创建备份。
// 返回内核备份摘要或预检、网络、加密错误。上下文只沿本次调用传递，不影响并发实时同步。
func (e *Engine) CreateDeviceBackup(ctx context.Context, force bool) (map[string]any, error) {
	ctx, err := e.archiveContext(ctx, "full_backup")
	if err != nil {
		return nil, err
	}
	return e.Engine.CreateDeviceBackup(ctx, force)
}

// RestoreDeviceBackup 从 key（string，远端路径）恢复 modules（[]string，用户选中模块）。
// ctx（context.Context）控制取消，返回逐模块统计或预检、恢复错误。
func (e *Engine) RestoreDeviceBackup(ctx context.Context, key string, modules []string) (map[string]wb.RestoreResult, error) {
	ctx, err := e.archiveContext(ctx, "pre_restore_guard")
	if err != nil {
		return nil, err
	}
	return e.Engine.RestoreDeviceBackup(ctx, key, modules)
}

// archiveRoute 给 next（http.Handler，内核路由）提供归档上下文，返回中间件。预检失败返回错误并停止写入。
func (e *Engine) archiveRoute(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := e.BackendOverride.(*datasetBackend); ok && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sync/test") {
			e.testUnsaved(w, r)
			return
		}
		purpose := ""
		if r.Method == http.MethodPost {
			switch {
			case strings.HasSuffix(r.URL.Path, "/sync/backups"):
				purpose = "full_backup"
			case strings.HasSuffix(r.URL.Path, "/sync/backups/restore"), strings.HasSuffix(r.URL.Path, "/sync/snapshots/restore"):
				purpose = "pre_restore_guard"
			}
		}
		if purpose != "" {
			ctx, err := e.archiveContext(r.Context(), purpose)
			if err != nil {
				httpx.WriteErr(w, http.StatusBadRequest, err)
				return
			}
			r = r.WithContext(context.WithValue(ctx, restoreIntent{}, purpose == "pre_restore_guard"))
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
