package notes

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/tp-life/workbench/httpx"
)

// AIScopeKind 定义知识库问答的七种显式范围（由窄到宽，扩大范围须用户主动切换）。
type AIScopeKind string

const (
	AIScopeSelection AIScopeKind = "selection"
	AIScopeNote      AIScopeKind = "note"
	AIScopeNotes     AIScopeKind = "notes"
	AIScopeFolder    AIScopeKind = "folder"
	AIScopeSearch    AIScopeKind = "search"
	AIScopeKB        AIScopeKind = "kb"
	AIScopeWorkbench AIScopeKind = "workbench"
)

// AIEvidenceReq 描述受控证据检索请求。
type AIEvidenceReq struct {
	Scope         AIScopeKind `json:"scope"`
	Question      string      `json:"question"`
	SelectionText string      `json:"selection_text,omitempty"`
	NoteID        string      `json:"note_id,omitempty"`
	NoteIDs       []string    `json:"note_ids,omitempty"`
	FolderID      string      `json:"folder_id,omitempty"`
	SearchQuery   string      `json:"search_query,omitempty"`
	MaxChars      int         `json:"max_chars,omitempty"`
}

// AIEvidenceItem 是一条经权限二次核验、可溯源的笔记证据片段。
type AIEvidenceItem struct {
	EvidenceID     string    `json:"evidence_id"`
	NoteID         string    `json:"note_id"`
	NoteTitle      string    `json:"note_title"`
	NoteUpdatedAt  time.Time `json:"note_updated_at"`
	ParagraphIndex int       `json:"paragraph_index"`
	AnchorID       string    `json:"anchor_id,omitempty"`
	Snippet        string    `json:"snippet"`
}

// AIEvidenceRes 返回经过权限过滤与预算裁剪后的证据集合。
type AIEvidenceRes struct {
	Scope                AIScopeKind      `json:"scope"`
	Evidence             []AIEvidenceItem `json:"evidence"`
	TotalChars           int              `json:"total_chars"`
	ExcludedCount        int              `json:"excluded_count"`
	InsufficientEvidence bool             `json:"insufficient_evidence"`
}

// AIAskReq 描述显式授权的知识库问答请求。
type AIAskReq struct {
	AIEvidenceReq
	// Authorized 必须由用户在确认发送范围与证据预览后显式置为 true，否则拒绝调用外部模型。
	Authorized bool `json:"authorized"`
}

// AIAskRes 返回带可核验出处的问答结果。
type AIAskRes struct {
	Answer               string           `json:"answer"`
	Model                string           `json:"model,omitempty"`
	Citations            []AIEvidenceItem `json:"citations"`
	InsufficientEvidence bool             `json:"insufficient_evidence"`
}

// AIApplySuggestionReq 描述将 AI 回答或修改建议受控写入笔记的请求。
type AIApplySuggestionReq struct {
	Mode          string    `json:"mode"` // new_note | append | replace_body
	TargetNoteID  string    `json:"target_note_id,omitempty"`
	ParentID      string    `json:"parent_id,omitempty"`
	Title         string    `json:"title,omitempty"`
	Content       string    `json:"content"`
	BaseUpdatedAt time.Time `json:"base_updated_at,omitempty"`
	SourceNoteIDs []string  `json:"source_note_ids,omitempty"`
}

// AIApplySuggestionRes 返回受控写入后的笔记与可撤销修订 ID。
type AIApplySuggestionRes struct {
	Note       *Note  `json:"note"`
	RevisionID string `json:"revision_id,omitempty"`
}

// ReadEvidence 按给定范围检索并二次核权允许提供给 AI 的笔记证据：
// - 加锁笔记（含本机临时解锁）、自身/祖先 ai_exclude、回收站一律排除，不泄露标题、标签或正文；
// - 绝不自动扩大提问范围；
// - 不调用任何外部模型。
func (s *Store) ReadEvidence(ctx context.Context, req AIEvidenceReq) (AIEvidenceRes, error) {
	scope := req.Scope
	if scope == "" {
		scope = AIScopeNote
	}
	maxChars := req.MaxChars
	if maxChars <= 0 || maxChars > 24000 {
		maxChars = 8000
	}

	protMap, err := s.EffectiveProtectionMap()
	if err != nil {
		return AIEvidenceRes{}, err
	}
	res := AIEvidenceRes{Scope: scope, Evidence: []AIEvidenceItem{}}

	// 选区模式：若绑定了 note_id，必须先核验该笔记未被锁定/AI排除/进回收站。
	if scope == AIScopeSelection {
		if req.NoteID != "" {
			if prot, ok := protMap[req.NoteID]; !ok || !prot.AllowedForAI() {
				res.ExcludedCount++
				res.InsufficientEvidence = true
				return res, nil
			}
		}
		sel := strings.TrimSpace(req.SelectionText)
		if sel == "" {
			res.InsufficientEvidence = true
			return res, nil
		}
		sel = truncateRunes(sel, maxChars)
		title := "当前选区"
		var upd time.Time
		if req.NoteID != "" {
			if n, gerr := s.GetNote(req.NoteID); gerr == nil && n != nil {
				title = n.Title
				upd = n.UpdatedAt.UTC()
			}
		}
		res.Evidence = append(res.Evidence, AIEvidenceItem{
			EvidenceID:    "ev-1",
			NoteID:        req.NoteID,
			NoteTitle:     title,
			NoteUpdatedAt: upd,
			Snippet:       sel,
		})
		res.TotalChars = len([]rune(sel))
		return res, nil
	}

	// 收集范围内的候选笔记 ID（严格不越界）。
	var candidateIDs []string
	switch scope {
	case AIScopeNote:
		if id := strings.TrimSpace(req.NoteID); id != "" {
			candidateIDs = []string{id}
		}
	case AIScopeNotes:
		candidateIDs = req.NoteIDs
	case AIScopeFolder:
		if fid := strings.TrimSpace(req.FolderID); fid != "" {
			if sub, serr := s.NoteSubtreeIDs(fid); serr == nil {
				candidateIDs = sub
			}
		}
	case AIScopeSearch:
		qRes, qerr := s.QueryNotes(ctx, NoteQueryReq{
			Query: req.SearchQuery,
			ForAI: true,
			Limit: 30,
		})
		if qerr != nil {
			return AIEvidenceRes{}, qerr
		}
		for _, h := range qRes.Hits {
			candidateIDs = append(candidateIDs, h.ID)
		}
	case AIScopeKB, AIScopeWorkbench:
		q := strings.TrimSpace(req.Question)
		qRes, qerr := s.QueryNotes(ctx, NoteQueryReq{
			Query: q,
			ForAI: true,
			Limit: 20,
		})
		if qerr != nil {
			return AIEvidenceRes{}, qerr
		}
		for _, h := range qRes.Hits {
			candidateIDs = append(candidateIDs, h.ID)
		}
		// 若完整问句未直接命中，拆分关键词回查一次（仍在 ForAI=true 严格保护内）。
		if len(candidateIDs) == 0 && q != "" {
			for _, tok := range strings.Fields(q) {
				if len([]rune(tok)) < 2 {
					continue
				}
				if subRes, serr := s.QueryNotes(ctx, NoteQueryReq{Query: tok, ForAI: true, Limit: 10}); serr == nil {
					for _, h := range subRes.Hits {
						candidateIDs = append(candidateIDs, h.ID)
					}
				}
				if len(candidateIDs) >= 15 {
					break
				}
			}
		}
	}

	seen := map[string]bool{}
	evIdx := 0
	for _, id := range candidateIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		// 二次核权：任何不在允许集合内的笔记一律跳过并计数。
		prot, ok := protMap[id]
		if !ok || !prot.AllowedForAI() {
			res.ExcludedCount++
			continue
		}
		n, gerr := s.GetNote(id)
		if gerr != nil || n == nil || n.Locked || n.DeletedAt != nil || n.AIExclude {
			res.ExcludedCount++
			continue
		}
		// 剔除内部锚点标记，不展开可能指向受保护来源的实时引用。
		cleanBody := strings.TrimSpace(StripAnchors(n.Content))
		if cleanBody == "" {
			continue
		}
		remain := maxChars - res.TotalChars
		if remain < 80 {
			break
		}
		snippet := truncateRunes(cleanBody, min(remain, 1600))
		evIdx++
		res.Evidence = append(res.Evidence, AIEvidenceItem{
			EvidenceID:     fmt.Sprintf("ev-%d", evIdx),
			NoteID:         n.ID,
			NoteTitle:      n.Title,
			NoteUpdatedAt:  n.UpdatedAt.UTC(),
			ParagraphIndex: 0,
			Snippet:        snippet,
		})
		res.TotalChars += len([]rune(snippet))
	}

	res.InsufficientEvidence = len(res.Evidence) == 0
	return res, nil
}

// AskKnowledgeBase 执行受控知识库问答：必须显式授权，仅发送二次核权后的证据。
func (m *Module) AskKnowledgeBase(ctx context.Context, req AIAskReq) (AIAskRes, error) {
	if !req.Authorized {
		return AIAskRes{}, errors.New("未获得外部模型发送授权，请先确认范围与证据预览")
	}
	if strings.TrimSpace(req.Question) == "" {
		return AIAskRes{}, errors.New("问题不能为空")
	}
	evRes, err := m.st.ReadEvidence(ctx, req.AIEvidenceReq)
	if err != nil {
		return AIAskRes{}, err
	}
	if evRes.InsufficientEvidence {
		return AIAskRes{
			Answer:               "在当前授权范围内未找到足够的可读笔记证据，无法回答该问题（已自动排除加锁、回收站及 AI 排除的笔记）。",
			Citations:            []AIEvidenceItem{},
			InsufficientEvidence: true,
		}, nil
	}
	if m.AI == nil || !m.AI.Configured() {
		return AIAskRes{}, errors.New("未配置 AI 模型服务，请先在设置中配置")
	}

	var userPrompt strings.Builder
	userPrompt.WriteString("请严格仅依据以下授权证据回答问题，每条结论用 [ev-编号] 标明出处；若证据不足请直接说明，禁止编造。\n\n")
	for _, ev := range evRes.Evidence {
		fmt.Fprintf(&userPrompt, "[%s] 标题：%s\n内容：%s\n\n", ev.EvidenceID, ev.NoteTitle, ev.Snippet)
	}
	fmt.Fprintf(&userPrompt, "问题：%s", strings.TrimSpace(req.Question))

	sysPrompt := "你是严谨的个人知识库助手。你只能基于用户提供的授权证据作答，用 [ev-编号] 引用出处；证据不足时直接说明。"
	answer, modelName, err := m.AI.Complete(ctx, sysPrompt, userPrompt.String())
	if err != nil {
		return AIAskRes{}, err
	}
	return AIAskRes{
		Answer:               strings.TrimSpace(answer),
		Model:                modelName,
		Citations:            evRes.Evidence,
		InsufficientEvidence: false,
	}, nil
}

// ApplyAISuggestion 将用户手动接受的 AI 建议受控写入笔记（写入前强制校验权限与基线并留存修订快照，可一键撤销）。
func (m *Module) ApplyAISuggestion(req AIApplySuggestionReq) (AIApplySuggestionRes, error) {
	content := strings.TrimSpace(req.Content)
	if content == "" {
		return AIApplySuggestionRes{}, errors.New("写入内容不能为空")
	}
	// 核验来源保护要求：若任意有效来源开启了 AI 排除，新建笔记也继承保护标记。
	inheritAIExclude := false
	for _, sid := range req.SourceNoteIDs {
		if prot, err := m.st.NoteProtection(sid); err == nil && prot.EffectiveAIExclude {
			inheritAIExclude = true
		}
	}

	switch strings.ToLower(strings.TrimSpace(req.Mode)) {
	case "new_note":
		title := strings.TrimSpace(req.Title)
		if title == "" {
			title = "AI 知识库整理"
		}
		var refs []string
		for _, sid := range req.SourceNoteIDs {
			if sid = strings.TrimSpace(sid); sid != "" {
				refs = append(refs, fmt.Sprintf("[[%s]]", sid))
			}
		}
		body := content
		if len(refs) > 0 {
			body = fmt.Sprintf("> 参考出处：%s\n\n%s\n", strings.Join(refs, " · "), content)
		}
		created, err := m.st.CreateNote(Note{
			ParentID:  strings.TrimSpace(req.ParentID),
			Title:     title,
			Content:   body,
			AIExclude: inheritAIExclude,
		})
		if err != nil {
			return AIApplySuggestionRes{}, err
		}
		m.changed(created.ID)
		return AIApplySuggestionRes{Note: created}, nil

	case "append", "replace_body":
		targetID := strings.TrimSpace(req.TargetNoteID)
		if targetID == "" {
			return AIApplySuggestionRes{}, errors.New("缺少目标笔记 ID")
		}
		cur, err := m.st.GetNote(targetID)
		if err != nil {
			return AIApplySuggestionRes{}, err
		}
		prot, _ := m.st.NoteProtection(targetID)
		if !prot.AllowedForAI() {
			return AIApplySuggestionRes{}, errors.New("目标笔记已加锁、在回收站或已开启 AI 排除，禁止 AI 写入")
		}
		if !req.BaseUpdatedAt.IsZero() && !cur.UpdatedAt.UTC().Truncate(time.Millisecond).Equal(req.BaseUpdatedAt.UTC().Truncate(time.Millisecond)) {
			return AIApplySuggestionRes{}, errors.New("目标笔记在预览后已被修改，请刷新后重新确认写入")
		}
		rev, _, err := m.st.SaveNoteRevision(cur.ID, cur.Title, cur.Icon, cur.Content, nil, "external", "AI 建议写入前快照")
		if err != nil {
			return AIApplySuggestionRes{}, err
		}
		revID := ""
		if rev != nil {
			revID = rev.ID
		} else if list, lerr := m.st.ListNoteRevisions(cur.ID); lerr == nil && len(list) > 0 {
			revID = list[0].ID
		}
		nextBody := content
		if req.Mode == "append" {
			base := strings.TrimRight(cur.Content, "\n")
			if base != "" {
				nextBody = base + "\n\n" + content + "\n"
			}
		}
		updated, err := m.st.UpdateNote(cur.ID, NotePatch{Content: &nextBody})
		if err != nil {
			return AIApplySuggestionRes{}, err
		}
		m.changed(cur.ID)
		return AIApplySuggestionRes{Note: updated, RevisionID: revID}, nil

	default:
		return AIApplySuggestionRes{}, errors.New("不支持的 AI 写入模式：" + req.Mode)
	}
}

// ---------------------------------------------------------------- HTTP handlers (Phase 8)

func (m *Module) handleAIEvidence(w http.ResponseWriter, r *http.Request) {
	var req AIEvidenceReq
	if err := decode(w, r, &req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := m.st.ReadEvidence(r.Context(), req)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (m *Module) handleAIAsk(w http.ResponseWriter, r *http.Request) {
	var req AIAskReq
	if err := decode(w, r, &req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := m.AskKnowledgeBase(r.Context(), req)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (m *Module) handleAIApply(w http.ResponseWriter, r *http.Request) {
	var req AIApplySuggestionReq
	if err := decode(w, r, &req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := m.ApplyAISuggestion(req)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}
