package assets

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"

	projectscontract "dashbord/modules/projects/contract"
)

const (
	capNotesScanContentV1 = "notes.scan_content.v1"
	capNotesMetaV1        = "notes.meta.v1"
	capNotesListV1        = "notes.list.v1"
)

type noteScanContentReq struct {
	Contains string `json:"contains"`
}

type noteScanBody struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

type noteScanContentRes struct {
	Notes []noteScanBody `json:"notes"`
}

type noteMetaReq struct {
	IDs []string `json:"ids"`
}

type noteMetaItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type noteMetaRes struct {
	Notes []noteMetaItem `json:"notes"`
}

type noteListReq struct{}

type noteListItem struct {
	ID     string `json:"id"`
	Locked bool   `json:"locked"`
}

type noteListRes struct {
	Notes []noteListItem `json:"notes"`
}

var (
	capNotesScanContent = broker.Cap[noteScanContentReq, noteScanContentRes](capNotesScanContentV1)
	capNotesMeta        = broker.Cap[noteMetaReq, noteMetaRes](capNotesMetaV1)
	capNotesList        = broker.Cap[noteListReq, noteListRes](capNotesListV1)
)

// AssetUsageNote describes a note that references an asset.
type AssetUsageNote struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// AssetUsageCollection describes a collection containing or using an asset as cover.
type AssetUsageCollection struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ProjectID string `json:"project_id,omitempty"`
	IsCover   bool   `json:"is_cover,omitempty"`
}

// AssetUsageProject describes a project linked through one of the asset's collections.
type AssetUsageProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// AssetUsages summarizes everywhere an asset is referenced across notes, collections, and projects.
type AssetUsages struct {
	AssetID             string                 `json:"asset_id"`
	Notes               []AssetUsageNote       `json:"notes"`
	EncryptedNotesCount int                    `json:"encrypted_notes_count"`
	Collections         []AssetUsageCollection `json:"collections"`
	Projects            []AssetUsageProject    `json:"projects"`
}

// findAssetUsages queries collections locally and queries notes/projects via broker capabilities.
func (m *Module) findAssetUsages(ctx context.Context, a Asset) (AssetUsages, error) {
	out := AssetUsages{
		AssetID:     a.ID,
		Notes:       []AssetUsageNote{},
		Collections: []AssetUsageCollection{},
		Projects:    []AssetUsageProject{},
	}

	// 1. Collections containing this asset or referencing it as cover_asset_id.
	colls, err := m.st.ListAssetCollections()
	if err != nil {
		return out, err
	}
	inColl := map[string]bool{}
	for _, cid := range a.CollectionIDs {
		inColl[cid] = true
	}
	projectIDs := map[string]bool{}
	for _, c := range colls {
		isMember := inColl[c.ID]
		isCover := c.CoverAssetID == a.ID
		if !isMember && !isCover {
			continue
		}
		out.Collections = append(out.Collections, AssetUsageCollection{
			ID:        c.ID,
			Name:      c.Name,
			ProjectID: c.ProjectID,
			IsCover:   isCover,
		})
		if c.ProjectID != "" {
			projectIDs[c.ProjectID] = true
		}
	}

	// 2. Linked projects via projects.local_refs.v1 (optional).
	if len(projectIDs) > 0 && m.Broker != nil {
		res, bErr := projectscontract.LocalRefsV1.Invoke(ctx, m.Broker, m.ID(), projectscontract.LocalRefsReq{})
		if bErr == nil {
			byID := map[string]string{}
			for _, p := range res.Projects {
				byID[p.ID] = p.Name
			}
			for pid := range projectIDs {
				name := byID[pid]
				if name == "" {
					name = pid
				}
				out.Projects = append(out.Projects, AssetUsageProject{ID: pid, Name: name})
			}
		} else {
			for pid := range projectIDs {
				out.Projects = append(out.Projects, AssetUsageProject{ID: pid, Name: pid})
			}
		}
		sort.Slice(out.Projects, func(i, j int) bool { return out.Projects[i].Name < out.Projects[j].Name })
	} else if len(projectIDs) > 0 {
		for pid := range projectIDs {
			out.Projects = append(out.Projects, AssetUsageProject{ID: pid, Name: pid})
		}
		sort.Slice(out.Projects, func(i, j int) bool { return out.Projects[i].ID < out.Projects[j].ID })
	}

	// 3. Notes referencing this asset by asset ID or object key via notes.scan_content.v1.
	if m.Broker != nil {
		needles := []string{a.ID}
		if key := strings.TrimSpace(a.ObjectKey); key != "" {
			needles = append(needles, key)
			if esc := escapeObjectKeyPath(key); esc != key {
				needles = append(needles, esc)
			}
		}
		matchedNoteIDs := map[string]bool{}
		notesAvailable := true
		for _, needle := range needles {
			if needle == "" {
				continue
			}
			res, bErr := capNotesScanContent.Invoke(ctx, m.Broker, m.ID(), noteScanContentReq{Contains: needle})
			if bErr != nil {
				if broker.IsUnavailable(bErr) || errors.Is(bErr, module.ErrModuleDisabled) {
					notesAvailable = false
					break
				}
				continue
			}
			for _, nb := range res.Notes {
				matchedNoteIDs[nb.ID] = true
			}
		}
		if notesAvailable && len(matchedNoteIDs) > 0 {
			ids := make([]string, 0, len(matchedNoteIDs))
			for nid := range matchedNoteIDs {
				ids = append(ids, nid)
			}
			if meta, mErr := capNotesMeta.Invoke(ctx, m.Broker, m.ID(), noteMetaReq{IDs: ids}); mErr == nil {
				for _, n := range meta.Notes {
					title := strings.TrimSpace(n.Title)
					if title == "" {
						title = "无标题笔记"
					}
					out.Notes = append(out.Notes, AssetUsageNote{ID: n.ID, Title: title})
				}
			}
		}
		if notesAvailable {
			if list, lErr := capNotesList.Invoke(ctx, m.Broker, m.ID(), noteListReq{}); lErr == nil {
				for _, n := range list.Notes {
					if n.Locked {
						out.EncryptedNotesCount++
					}
				}
			}
		}
	}

	return out, nil
}

func escapeObjectKeyPath(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func (m *Module) handleItemUsages(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	a, err := m.st.GetAsset(id)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("素材不存在"))
		return
	}
	usages, err := m.findAssetUsages(r.Context(), a)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, usages)
}
