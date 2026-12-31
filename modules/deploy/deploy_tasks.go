// 后台发布任务在请求内完成授权和版本绑定，执行队列不得自行扩大目标。
package deploy

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/tasks"
	"dashbord/modules/hostkit/model"
)

func (s *Server) handleListDeployTasks(w http.ResponseWriter, r *http.Request) {
	includeLogs := r.URL.Query().Get("logs") == "1" || r.URL.Query().Get("logs") == "true"
	writeJSON(w, http.StatusOK, s.DeployTasks.List(includeLogs))
}

// handleReviewDeployTask 接收 w（响应）、r（只读发布预览请求），无返回值。任何目标不可访问时不签发确认号。
func (s *Server) handleReviewDeployTask(w http.ResponseWriter, r *http.Request) {
	s.submitDeployment(w, r, true)
}

// handleStartDeployTask 接收 w（响应）、r（已确认交付意图），无返回值。同号重放仅返回原任务，不重新执行。
func (s *Server) handleStartDeployTask(w http.ResponseWriter, r *http.Request) {
	s.submitDeployment(w, r, false)
}

// deliveryAccess 接收 req（包含完整目标与版本的请求），返回当前允许的实例版本集合或校验错误。
// 预览和确认分别检查本机授权，不缓存权限判定。核对历史回执允许版本前进，新执行仍需匹配原清单。
func (s *Server) deliveryAccess(req tasks.DeployTaskRequest) (delivery.TargetVersions, error) {
	ids, err := req.TargetIDs()
	if err != nil {
		return nil, err
	}
	authorized := make(delivery.TargetVersions, len(ids))
	for _, id := range ids {
		d, err := s.Store.GetDeployment(id)
		if err != nil || d == nil || d.ID != id || d.HostMissing {
			return nil, delivery.ErrTargetChanged
		}
		if model.IsLocalHostID(d.HostID) {
			if guard := s.effectiveLocalGuard(); guard != nil {
				if err := guard(); err != nil {
					return nil, err
				}
			}
		}
		authorized[id] = d.UpdatedAt
	}
	return authorized, nil
}

// submitDeployment 接收 w（响应）、r（参数）、preview（仅预览标记），无返回值。权限检查和请求解析统一，不允许旧端绕过确认。
func (s *Server) submitDeployment(w http.ResponseWriter, r *http.Request, preview bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	var attempt tasks.ReviewAttempt
	if preview {
		attempt = s.DeployTasks.BeginReview()
	}
	var req tasks.DeployTaskRequest
	if !decodeDeliveryInput(http.MaxBytesReader(w, r.Body, 1<<20), &req, false) {
		// 正文带有重复字段或尾随操作时也不能保留刚提交的确认供随后重放。
		if !preview {
			s.DeployTasks.DiscardReview(req.Confirmation)
		}
		writeErr(w, http.StatusBadRequest, errors.New("无法解析交付请求"))
		return
	}
	authorized, err := s.deliveryAccess(req)
	if err != nil {
		// 入口授权拒绝发生在任务管理器之前，也必须让此前领取的预览失效。
		if !preview {
			s.DeployTasks.DiscardReview(req.Confirmation)
		}
		if errors.Is(err, delivery.ErrTargetChanged) {
			writeErr(w, http.StatusConflict, err)
		} else {
			writeGuardErr(w, err)
		}
		return
	}
	if preview {
		review, err := attempt.Prepare(r.Context(), req)
		if err != nil {
			writeErr(w, http.StatusConflict, err)
			return
		}
		writeJSON(w, http.StatusOK, review)
		return
	}
	snap, err := s.DeployTasks.StartAuthorized(r.Context(), req, authorized)
	if errors.Is(err, tasks.ErrReceiptUnavailable) {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	if errors.Is(err, delivery.ErrTargetChanged) || errors.Is(err, delivery.ErrRequestConflict) || errors.Is(err, delivery.ErrReviewRequired) {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if snap.Replayed {
		writeJSON(w, http.StatusOK, snap)
		return
	}
	writeJSON(w, http.StatusCreated, snap)
}

// handleGetDeployTask 接收 w（http.ResponseWriter）和 r（*http.Request，任务号），无返回值。
// 存储不可用时返回 503，不能把无法核实的执行意图报告成不存在。
func (s *Server) handleGetDeployTask(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := chi.URLParam(r, "id")
	var snap *tasks.DeployTaskSnapshot
	var err error
	if r.URL.Query().Get("receipt") == "1" {
		snap, err = s.DeployTasks.Receipt(id)
	} else {
		snap, err = s.DeployTasks.Get(id, true)
	}
	if errors.Is(err, tasks.ErrReceiptUnavailable) {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleCancelDeployTask(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	snap, err := s.DeployTasks.Cancel(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleClearFinishedDeployTasks(w http.ResponseWriter, r *http.Request) {
	removed := s.DeployTasks.ClearFinished()
	writeJSON(w, http.StatusOK, map[string]int{"removed": removed})
}

// handleWSDeployTask 接收 w（http.ResponseWriter）和 r（*http.Request，任务订阅），无返回值。
// 无法读取时报告查询错误。已归档任务仅发送快照，连接断开不会取消或重发任务。
func (s *Server) handleWSDeployTask(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	snap, ch, unsub, err := s.DeployTasks.Subscribe(id)
	if errors.Is(err, tasks.ErrReceiptUnavailable) {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	defer unsub()

	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	s.streamDelivery(r, conn, snap, ch)
}

// streamDelivery 接收 r（订阅上下文）、conn（实时连接）、snap（任务快照）和 ch（状态流），无返回值。
// 连接关闭后只释放订阅，慢客户端丢失终态时按原任务号回读一次，永不重复提交。
func (s *Server) streamDelivery(r *http.Request, conn *websocket.Conn, snap *tasks.DeployTaskSnapshot, ch <-chan tasks.DeployTaskEvent) {
	id := snap.ID
	out := &wsWriter{Conn: conn}

	if err := out.SendJSON(map[string]any{
		"type": "snapshot",
		"task": snap,
	}); err != nil {
		return
	}
	if snap.Status != "running" {
		return
	}

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-closed:
			return
		case <-r.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				// 慢客户端可能丢帧，结束前按原任务号重读完整快照和终态。
				if final, err := s.DeployTasks.Get(id, true); err == nil {
					_ = out.SendJSON(map[string]any{"type": "snapshot", "task": final})
					_ = out.SendJSON(map[string]any{"type": tasks.TerminalEventType(final.Status), "task": final, "message": final.Summary})
				}
				return
			}
			if err := out.SendJSON(ev); err != nil {
				return
			}
			if ev.Type == "done" || ev.Type == "error" || ev.Type == "cancelled" {
				return
			}
		}
	}
}
