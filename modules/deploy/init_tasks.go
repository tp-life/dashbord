package deploy

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"dashbord/modules/deploy/tasks"
	"dashbord/modules/hostkit/model"
)

func (s *Server) handleListInitTasks(w http.ResponseWriter, r *http.Request) {
	includeLogs := r.URL.Query().Get("logs") == "1" || r.URL.Query().Get("logs") == "true"
	writeJSON(w, http.StatusOK, s.InitTasks.List(includeLogs))
}

func (s *Server) handleStartInitTasks(w http.ResponseWriter, r *http.Request) {
	var body struct {
		HostIDs      []string `json:"host_ids"`
		ScriptIDs    []string `json:"script_ids"`
		CustomScript string   `json:"custom_script"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	for _, hid := range body.HostIDs {
		if model.IsLocalHostID(hid) {
			writeErr(w, http.StatusBadRequest, errors.New("本机虚拟主机不支持执行初始化脚本"))
			return
		}
	}
	created, err := s.InitTasks.Start(body.HostIDs, body.ScriptIDs, body.CustomScript)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleGetInitTask(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	snap, err := s.InitTasks.Get(id, true)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleCancelInitTask(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	snap, err := s.InitTasks.Cancel(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleDeleteInitTask(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := s.InitTasks.Delete(id); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleClearFinishedInitTasks(w http.ResponseWriter, r *http.Request) {
	removed := s.InitTasks.ClearFinished()
	writeJSON(w, http.StatusOK, map[string]int{"removed": removed})
}

// handleWSInitTask streams a background init task's history + live updates.
// Disconnecting the WebSocket ONLY unsubscribes and NEVER cancels the running task.
func (s *Server) handleWSInitTask(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	snap, ch, unsub, err := s.InitTasks.Subscribe(id)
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
				// Task finished; some frames may have been dropped for a slow client, so resync
				// with a full snapshot and always deliver a terminal event.
				if final, err := s.InitTasks.Get(id, true); err == nil {
					_ = out.SendJSON(map[string]any{"type": "snapshot", "task": final})
					_ = out.SendJSON(map[string]any{"type": tasks.TerminalEventType(final.Status), "task": final, "message": final.Error})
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
