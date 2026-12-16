package collect

import (
	"log"
	"net/http"
	"strconv"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// 回收站: DELETE /items/{id} moves an item here. Purging is only reachable from the panel itself:
// these routes are deliberately missing from the API token whitelist (core/token_scopes.go).

func (m *Module) handleTrash(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	items, next, err := m.st.ListCollectTrash(q.Get("q"), q.Get("cursor"), limit)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "next": next, "retention_days": store.TrashRetentionDays})
}

func (m *Module) handleRestore(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := m.st.RestoreCollectItem(id); err != nil {
		writeErr(w, err)
		return
	}
	it, err := m.st.GetCollectItem(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	m.changed("恢复收藏: " + it.Title)
	httpx.WriteJSON(w, http.StatusOK, it)
}

func (m *Module) handlePurge(w http.ResponseWriter, r *http.Request) {
	if err := m.st.PurgeCollectItem(chi.URLParam(r, "id")); err != nil {
		writeErr(w, err)
		return
	}
	m.changed("彻底删除收藏")
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) handleEmptyTrash(w http.ResponseWriter, _ *http.Request) {
	n, err := m.st.PurgeCollectTrash(time.Time{})
	if n > 0 {
		m.changed("清空收藏回收站")
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"purged": n})
}

// purgeExpired drops items that stayed in the bin longer than the retention period.
func (m *Module) purgeExpired(now time.Time) {
	n, err := m.st.PurgeCollectTrash(now.UTC().AddDate(0, 0, -store.TrashRetentionDays))
	if err != nil {
		log.Printf("收藏：清理回收站失败: %v", err)
	}
	if n > 0 {
		m.changed("清理过期的回收站收藏")
	}
}
