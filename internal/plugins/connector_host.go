package plugins

import (
	"context"
	"net/http"

	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// ConnectorHostResolver returns the identity a dynamic external connector uses on the host API:
// a synthetic plugin row carrying its ID, display name and approved permissions / hosts. It
// returns an HTTP status and error when the connector does not exist or is not enabled and
// trusted on this device.
type ConnectorHostResolver func(r *http.Request, id string) (*store.Plugin, int, error)

// MountConnectorHost mounts the host API for dynamic external connectors
// (/api/connector-host/v1/{id}/*). It reuses the plugin
// handlers, permission checks included, minus what belongs to installed plugins only: KV storage,
// declarative settings and projected calendar items (connectors keep their data upstream).
func (m *Module) MountConnectorHost(r chi.Router, resolve ConnectorHostResolver) {
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			id, err := urlParam(req, "id")
			if err != nil {
				httpx.WriteErr(w, http.StatusBadRequest, err)
				return
			}
			p, code, err := resolve(req, id)
			if err != nil {
				httpx.WriteErr(w, code, err)
				return
			}
			// Connectors reach their own upstream through /api/x/<id>; ctx.net.fetch keeps the
			// public-only SSRF guard.
			p.AllowLocalNetwork = false
			next.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), ctxKey{}, p)))
		})
	})

	r.Post("/fetch", m.hostFetch)
	r.Post("/fetch/stream", m.hostFetchStream)

	r.Post("/notify", need(m.hostNotify, PermNotify))
	r.Post("/tasks", need(m.hostTaskStart, PermTasks))
	r.Patch("/tasks/{taskId}", need(m.hostTaskUpdate, PermTasks))
	r.Post("/activity", need(m.hostActivity, PermActivity))

	r.Get("/schedule/events", need(m.hostScheduleList, PermScheduleRead))
	r.Post("/schedule/events", need(m.forwardTo(http.MethodPost, "/api/schedule/events"), PermScheduleWrite))

	r.Get("/todos", need(m.forwardTo(http.MethodGet, "/api/schedule/todos"), PermTodosRead))
	r.Post("/todos", need(m.forwardTo(http.MethodPost, "/api/schedule/todos"), PermTodosWrite))
	r.Put("/todos/{todoId}", need(m.forwardTodo(http.MethodPut, ""), PermTodosWrite))
	r.Post("/todos/{todoId}/toggle", need(m.forwardTodo(http.MethodPost, "/toggle"), PermTodosWrite))
	r.Delete("/todos/{todoId}", need(m.forwardTodo(http.MethodDelete, ""), PermTodosWrite))

	r.Get("/notes", need(m.hostNotesSearch, PermNotesRead))
	r.Post("/notes", need(m.hostNotesCreate, PermNotesWrite))
	r.Post("/notes/{noteId}/append", need(m.hostNotesAppend, PermNotesWrite))

	r.Post("/ai/complete", need(m.hostAI, PermAIInvoke))

	r.Get("/db/{collection}", need(m.hostDBQuery, PermCollections))
	r.Get("/db/{collection}/{recordId}", need(m.hostDBGet, PermCollections))
	r.Put("/db/{collection}/{recordId}", need(m.hostDBPut, PermCollections))
	r.Patch("/db/{collection}/{recordId}", need(m.hostDBPatch, PermCollections))
	r.Delete("/db/{collection}/{recordId}", need(m.hostDBDelete, PermCollections))

	r.Post("/blobs", need(m.hostBlobPut, PermCollections))
	r.Get("/blobs/{sha}", need(m.hostBlobGet, PermCollections))
	r.Head("/blobs/{sha}", need(m.hostBlobHead, PermCollections))
	r.Delete("/blobs/{sha}", need(m.hostBlobDelete, PermCollections))

	r.Get("/capabilities", m.hostCapabilitiesList)
	r.Post("/capabilities/call", m.hostConnectorCapabilityCall)
}

// ConnectorPermLabels lists the host permissions a connector manifest may declare (no storage:
// connectors keep their data in the external program).
func ConnectorPermLabels() map[string]string {
	out := map[string]string{}
	for k, v := range PermLabels {
		if k == PermStorage || k == PermStorageSecret {
			continue
		}
		out[k] = v
	}
	return out
}

// ReservedID reports whether id is a builtin module ID or a shell / management route.
func ReservedID(id string) bool { return reservedIDs[id] }

// ValidID reports whether id has the plugin / connector ID shape.
func ValidID(id string) bool { return idRe.MatchString(id) }

// SafeAPIPath reports whether p is an absolute URL path without traversal, query or scheme.
func SafeAPIPath(p string) bool {
	if p == "" || p[0] != '/' {
		return false
	}
	if p == "/" {
		return true
	}
	return SafeRelPath(p[1:])
}
