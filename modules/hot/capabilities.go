package hot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

const capNotesCreateV1 = "notes.create.v1"

type noteCreateReq struct {
	ParentID string `json:"parent_id,omitempty"`
	Title    string `json:"title"`
	Markdown string `json:"markdown,omitempty"`
}

type noteCreateRes struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

var capNotesCreate = broker.Cap[noteCreateReq, noteCreateRes](capNotesCreateV1)

// RegisterCapabilities publishes hot's ranked topic cluster query and native-fidelity Markdown
// note export capabilities (`hot.clusters.v1`, `hot.to_note.v1`) onto CapabilityBroker.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	man := m.Manifest()

	_ = b.Provide(
		"hot",
		man.MustCapability("hot.clusters.v1"),
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req struct {
				Category string `json:"category,omitempty"`
				Rising   bool   `json:"rising,omitempty"`
				Matched  bool   `json:"matched,omitempty"`
				Unseen   bool   `json:"unseen,omitempty"`
				Limit    int    `json:"limit,omitempty"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &req); err != nil {
					return nil, err
				}
			}
			limit := req.Limit
			if limit <= 0 {
				limit = 50
			}
			if limit > maxClusters {
				limit = maxClusters
			}
			clusters, err := m.clusters()
			if err != nil {
				return nil, err
			}
			cat := strings.TrimSpace(req.Category)
			out := make([]ClusterView, 0, min(len(clusters), limit))
			for _, c := range clusters {
				if cat == "tech" && c.Category != "tech" {
					continue
				}
				if cat == "general" && c.Category != "general" {
					continue
				}
				if req.Rising && !c.Rising {
					continue
				}
				if req.Matched && len(c.MatchedKeywords) == 0 {
					continue
				}
				if req.Unseen && c.Seen {
					continue
				}
				out = append(out, c)
				if len(out) >= limit {
					break
				}
			}
			return map[string]any{"clusters": out}, nil
		},
	)

	_ = b.Provide(
		"hot",
		man.MustCapability("hot.to_note.v1"),
		func(ctx context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			if m.Broker == nil {
				return nil, module.ErrModuleDisabled
			}
			var in struct {
				ClusterID string   `json:"cluster_id,omitempty"`
				ParentID  string   `json:"parent_id,omitempty"`
				Title     string   `json:"title,omitempty"`
				URL       string   `json:"url,omitempty"`
				Desc      string   `json:"desc,omitempty"`
				Why       string   `json:"why,omitempty"`
				Comments  string   `json:"comments,omitempty"`
				Platforms []string `json:"platforms,omitempty"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if cid := strings.TrimSpace(in.ClusterID); cid != "" {
				c, err := m.clusterByID(cid)
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(in.Title) == "" {
					in.Title = c.Title
				}
				if strings.TrimSpace(in.URL) == "" {
					in.URL = c.URL
				}
				if strings.TrimSpace(in.Desc) == "" {
					in.Desc = c.Desc
				}
				if len(in.Platforms) == 0 {
					in.Platforms = c.Platforms
				}
				if strings.TrimSpace(in.Why) == "" {
					if why, werr := m.st.GetHotAI(c.ID, "why", aiWhyTTL); werr == nil && why != nil {
						in.Why = why.Content
					}
				}
				if strings.TrimSpace(in.Comments) == "" && c.HNItemID != "" {
					if cm, cerr := m.st.GetHotAI("hn:"+c.HNItemID, "comments", aiCommentsTTL); cerr == nil && cm != nil {
						in.Comments = cm.Content
					}
				}
			}
			if strings.TrimSpace(in.Title) == "" {
				return nil, errors.New("标题不能为空")
			}
			return m.saveNote(ctx, strings.TrimSpace(in.ParentID), in.Title, noteMarkdown(in.URL, in.Desc, in.Why, in.Comments, in.Platforms))
		},
	)
}

// saveNote creates a note through notes.create.v1.
func (m *Module) saveNote(ctx context.Context, parentID, title, md string) (noteCreateRes, error) {
	return capNotesCreate.Invoke(ctx, m.Broker, m.ID(), noteCreateReq{ParentID: parentID, Title: title, Markdown: md})
}

// noteMarkdown renders a topic (source, summary, AI explanation, comment digest) as a note body.
func noteMarkdown(srcURL, desc, why, comments string, platforms []string) string {
	var md strings.Builder
	if srcURL != "" {
		fmt.Fprintf(&md, "> 来源：%s\n> 平台：%s\n\n", srcURL, strings.Join(platforms, " · "))
	}
	if desc != "" {
		md.WriteString(desc + "\n\n")
	}
	if why != "" {
		md.WriteString("## 为什么火\n\n" + why + "\n\n")
	}
	if comments != "" {
		md.WriteString("## 社区讨论总结\n\n" + comments + "\n\n")
	}
	return md.String()
}
