// 本机报告任务只由宿主托管的单个循环推进。页面只提交经过身份校验的控制指令，断开连接不会重复执行。
package practice

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
)

// handleBatches 接收响应 w 与报告请求 r，无返回值。缺少面板身份、操作过期或读写失败时保留原任务，不输出数据库细节。
func (m *Module) handleBatches(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner := ""
	if m.DraftOwner != nil {
		owner = m.DraftOwner(r)
	}
	if owner == "" {
		writeJSON(w, 403, map[string]string{"error": "请确认当前工作台身份"})
		return
	}
	if r.Method == http.MethodPost {
		var cmd batchCommand
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if dec.Decode(&cmd) != nil || dec.Decode(new(any)) != io.EOF || uuid.Validate(cmd.ID) != nil || !cmd.Confirm {
			writeJSON(w, 400, map[string]string{"error": "请核对并确认任务操作"})
			return
		}
		if err := m.Store.changeBatch(owner, cmd, m.now()); err != nil {
			writeJSON(w, 409, map[string]string{"error": "操作未确认。请刷新任务和日期后核对，每人最多保留 8 个未结束任务"})
			return
		}
		// 多个浏览器的唤醒信号可合并，队列以数据库为准，不能因工作协程尚未启动阻塞用户请求。
		select {
		case m.batchWake <- struct{}{}:
		default:
		}
	}
	jobs, err := m.Store.batchList(owner)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "无法读取任务进度，请刷新核对"})
		return
	}
	writeJSON(w, 200, map[string]any{"jobs": jobs})
}

// runBatches 接收宿主开关查询 enabled，无返回值。启动时从上次提交的周期继续，停用时不取新任务，关机时撤销尚未提交的分段。
func (m *Module) runBatches(enabled func() bool) {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-m.batchWake:
		case <-timer.C:
		}
		// 无任务时只做低频兜底检查。每个分段间释放写锁和执行时间，允许用户控制和同步先行，失败任务等待明确重试。
		delay := 30 * time.Second
		if enabled() && m.ctx.Err() == nil {
			b, ok, err := m.Store.nextBatch()
			if err == nil && ok {
				saved, err := m.Store.processBatch(m.ctx, b, m.now())
				if m.ctx.Err() != nil {
					return
				}
				if err != nil {
					if m.Store.failBatch(b) == nil {
						delay = time.Second
					}
				} else {
					if saved {
						m.emitChanged()
					}
					delay = 350 * time.Millisecond
				}
			}
		}
		timer.Reset(delay)
	}
}
