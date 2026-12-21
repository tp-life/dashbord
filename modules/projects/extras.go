package projects

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
)

// ProjectNoteNode is a lightweight note summary returned in a project's linked note tree.
type ProjectNoteNode struct {
	ID        string    `json:"id"`
	ParentID  string    `json:"parent_id,omitempty"`
	Title     string    `json:"title"`
	Icon      string    `json:"icon,omitempty"`
	Depth     int       `json:"depth"`
	UpdatedAt time.Time `json:"updated_at"`
}

// handleNoteTree returns the linked primary note (projects.note_id) and its non-deleted descendant notes.
func (m *Module) handleNoteTree(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	noteID := strings.TrimSpace(p.NoteID)
	if noteID == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":   "unlinked",
			"note_id":  "",
			"root":     nil,
			"children": []ProjectNoteNode{},
		})
		return
	}
	if m.NoteTree == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":   "missing",
			"note_id":  noteID,
			"root":     nil,
			"children": []ProjectNoteNode{},
		})
		return
	}
	root, err := m.NoteTree.GetNote(noteID)
	if err != nil || root == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":   "missing",
			"note_id":  noteID,
			"root":     nil,
			"children": []ProjectNoteNode{},
		})
		return
	}
	allNotes, err := m.NoteTree.ListNotes()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	byParent := map[string][]NoteSummaryItem{}
	for _, n := range allNotes {
		if n.ParentID != "" {
			byParent[n.ParentID] = append(byParent[n.ParentID], n)
		}
	}
	for k := range byParent {
		sort.Slice(byParent[k], func(i, j int) bool {
			if byParent[k][i].Pinned != byParent[k][j].Pinned {
				return byParent[k][i].Pinned
			}
			if byParent[k][i].SortOrder != byParent[k][j].SortOrder {
				return byParent[k][i].SortOrder < byParent[k][j].SortOrder
			}
			return byParent[k][i].UpdatedAt.After(byParent[k][j].UpdatedAt)
		})
	}
	children := make([]ProjectNoteNode, 0)
	visited := map[string]bool{root.ID: true}
	var walk func(parentID string, depth int)
	walk = func(parentID string, depth int) {
		if depth > 6 {
			return
		}
		for _, ch := range byParent[parentID] {
			if visited[ch.ID] {
				continue
			}
			visited[ch.ID] = true
			children = append(children, ProjectNoteNode{
				ID:        ch.ID,
				ParentID:  ch.ParentID,
				Title:     ch.Title,
				Icon:      ch.Icon,
				Depth:     depth,
				UpdatedAt: ch.UpdatedAt,
			})
			walk(ch.ID, depth+1)
		}
	}
	walk(root.ID, 1)

	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "linked",
		"note_id": root.ID,
		"root": ProjectNoteNode{
			ID:        root.ID,
			ParentID:  root.ParentID,
			Title:     root.Title,
			Icon:      root.Icon,
			Depth:     0,
			UpdatedAt: root.UpdatedAt,
		},
		"children": children,
	})
}

type batchRequest struct {
	Action string   `json:"action"` // pull_behind | archive | unarchive
	IDs    []string `json:"ids,omitempty"`
}

type batchItemResult struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
	Error   string `json:"error,omitempty"`
}

// handleBatch performs safe batch operations across projects (pull behind repos, archive/unarchive).
func (m *Module) handleBatch(w http.ResponseWriter, r *http.Request) {
	var in batchRequest
	if !decode(w, r, &in) {
		return
	}
	list, err := m.st.ListProjects()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	wanted := map[string]bool{}
	for _, id := range in.IDs {
		if s := strings.TrimSpace(id); s != "" {
			wanted[s] = true
		}
	}

	switch in.Action {
	case "archive", "unarchive":
		if len(wanted) == 0 {
			writeErr(w, http.StatusBadRequest, errors.New("请先选择要操作的项目"))
			return
		}
		arch := in.Action == "archive"
		results := make([]batchItemResult, 0, len(wanted))
		for _, p := range list {
			if !wanted[p.ID] {
				continue
			}
			_, uerr := m.st.UpdateProjectMeta(p.ID, ProjectMeta{Archived: &arch})
			if uerr != nil {
				results = append(results, batchItemResult{ID: p.ID, Name: p.Name, OK: false, Error: uerr.Error()})
			} else {
				results = append(results, batchItemResult{ID: p.ID, Name: p.Name, OK: true})
			}
		}
		m.changed("批量更新项目归档状态")
		writeJSON(w, http.StatusOK, map[string]any{"results": results})

	case "pull_behind":
		targets := make([]Project, 0)
		for _, p := range list {
			if p.Archived || strings.TrimSpace(p.LocalDir) == "" {
				continue
			}
			if len(wanted) > 0 && !wanted[p.ID] {
				continue
			}
			if len(wanted) == 0 && (p.Git == nil || !p.Git.IsRepo || p.Git.Behind <= 0) {
				continue
			}
			targets = append(targets, p)
		}
		results := make([]batchItemResult, len(targets))
		sem := make(chan struct{}, 3)
		var wg sync.WaitGroup
		opCtx := context.WithoutCancel(r.Context())
		for i := range targets {
			wg.Add(1)
			sem <- struct{}{}
			go func(idx int, p Project) {
				defer wg.Done()
				defer func() { <-sem }()
				results[idx] = m.batchPullOne(opCtx, &p)
			}(i, targets[i])
		}
		wg.Wait()
		m.changed("批量拉取落后项目")
		writeJSON(w, http.StatusOK, map[string]any{"results": results})

	default:
		writeErr(w, http.StatusBadRequest, errors.New("不支持的批量操作："+in.Action))
	}
}

func (m *Module) batchPullOne(ctx context.Context, p *Project) batchItemResult {
	res := batchItemResult{ID: p.ID, Name: p.Name}
	dir := expandHome(p.LocalDir)
	if dir == "" {
		res.Error = "未设置本地目录"
		return res
	}
	m.opMu.Lock()
	if cur := m.busy[p.ID]; cur != "" {
		m.opMu.Unlock()
		res.Error = "正在执行 " + cur
		return res
	}
	m.busy[p.ID] = "pull"
	m.opMu.Unlock()
	defer func() {
		m.opMu.Lock()
		delete(m.busy, p.ID)
		m.opMu.Unlock()
	}()

	var execCfg *gitExecConfig
	var err error
	if p.GitAccountID != "" {
		viaProxy := false
		if p.GitAccountID != BuiltinGitHubAccountID {
			if acct, aerr := m.st.GetGitAccount(p.GitAccountID); aerr == nil {
				viaProxy = acct.ViaProxy
			}
		}
		execCfg, err = m.prepareGitExec(ctx, p.RepoRemote, p.GitAccountID, "", viaProxy)
		if execCfg != nil {
			defer execCfg.cleanup()
		}
	}
	var out string
	if err == nil {
		out, err = gitRemoteOpWithExec(ctx, dir, "pull", execCfg)
	}
	m.Refresh(ctx, p)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.OK = true
	res.Message = lastLines(out, 1)
	if res.Message == "" {
		res.Message = "已是最新"
	}
	return res
}
