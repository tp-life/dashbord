// 后台发布任务直接启动并返回任务快照，关闭观察连接不会中断执行。
package deploy

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/tasks"
)

func (s *Server) handleListDeployTasks(w http.ResponseWriter, r *http.Request) {
	includeLogs := r.URL.Query().Get("logs") == "1" || r.URL.Query().Get("logs") == "true"
	writeJSON(w, http.StatusOK, s.DeployTasks.List(includeLogs))
}

func (s *Server) handleStartDeployTask(w http.ResponseWriter, r *http.Request) {
	var req tasks.DeployTaskRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	checkIDs := append([]string(nil), req.DeploymentIDs...)
	if req.DeploymentID != "" {
		checkIDs = append(checkIDs, req.DeploymentID)
	}
	for _, did := range checkIDs {
		if dep, err := s.Store.GetDeployment(did); err == nil && dep != nil {
			if !s.checkLocalHostAllowed(w, dep.HostID) {
				return
			}
		}
	}
	snap, err := s.DeployTasks.Start(req)
	if errors.Is(err, deployer.ErrDeploymentBusy) {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, snap)
}

func (s *Server) handleGetDeployTask(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := chi.URLParam(r, "id")
	snap, err := s.DeployTasks.Get(id, true)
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

func (s *Server) handleWSDeployTask(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	snap, ch, unsub, err := s.DeployTasks.Subscribe(id)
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
