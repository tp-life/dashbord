package deploy

import (
	"encoding/json"
	"net/http"

	"github.com/tp-life/dashbord/modules/deploy/tasks"

	"github.com/go-chi/chi/v5"
)

func (s *Server) handleListDeployTasks(w http.ResponseWriter, r *http.Request) {
	includeLogs := r.URL.Query().Get("logs") == "1" || r.URL.Query().Get("logs") == "true"
	writeJSON(w, http.StatusOK, s.DeployTasks.List(includeLogs))
}

func (s *Server) handleStartDeployTask(w http.ResponseWriter, r *http.Request) {
	var req tasks.DeployTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	checkIDs := append([]string(nil), req.DeploymentIDs...)
	if req.DeploymentID != "" {
		checkIDs = append(checkIDs, req.DeploymentID)
	}
	for _, did := range checkIDs {
		if dep, err := s.Store.GetDeployment(did); err == nil {
			if !s.checkLocalHostAllowed(w, dep.HostID) {
				return
			}
		}
	}
	snap, err := s.DeployTasks.Start(req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, snap)
}

func (s *Server) handleGetDeployTask(w http.ResponseWriter, r *http.Request) {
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

// handleWSDeployTask streams a background deploy task's history + live updates.
// Disconnecting the WebSocket ONLY unsubscribes and NEVER cancels the running deployment.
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
