package assets

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

// ErrAINotConfigured is returned when no AI provider is attached/configured.
var ErrAINotConfigured = errors.New("AI 尚未配置")

// LLMImage is an inline base64-encoded image attached to a vision prompt.
type LLMImage struct {
	MediaType  string `json:"media_type"`
	Base64Data string `json:"data"`
}

// LLMMessage is one turn sent to LLMStreamer.
type LLMMessage struct {
	Role    string     `json:"role"`
	Content string     `json:"content"`
	Images  []LLMImage `json:"images,omitempty"`
}

// LLMRequest is the prompt payload passed to LLMStreamer.
type LLMRequest struct {
	System    string
	Messages  []LLMMessage
	MaxTokens int
}

// LLMResult is the response returned by LLMStreamer.
type LLMResult struct {
	Text  string
	Model string
}

// LLMStreamer decouples assets AI tagging from flagship internal/ai.
type LLMStreamer interface {
	Configured() bool
	Stream(ctx context.Context, req LLMRequest, onDelta func(string)) (LLMResult, error)
}

// AITagSuggestion is the structured result returned by the vision/LLM tagger.
type AITagSuggestion struct {
	AssetID       string   `json:"asset_id"`
	ExistingTags  []string `json:"existing_tags"`
	ExistingIDs   []string `json:"existing_tag_ids"`
	NewTags       []string `json:"new_tags"`
	Summary       string   `json:"summary"`
	OCRText       string   `json:"ocr_text"`
	Mood          string   `json:"mood"`
	Scene         string   `json:"scene"`
	Model         string   `json:"model,omitempty"`
	Applied       bool     `json:"applied"`
	UsedVisionImg bool     `json:"used_vision_image"`
}

func (m *Module) loadVisionImage(ctx context.Context, a Asset) (*LLMImage, error) {
	if a.Kind != AssetKindImage && a.Kind != AssetKindVideo {
		return nil, nil
	}
	// Prefer cached thumbnail (JPEG <= 480px, compact and fast); generate lazily if missing.
	readCached := func() (*LLMImage, bool) {
		c, err := m.st.GetAssetMediaCache(a.ID)
		if err != nil {
			return nil, false
		}
		rel := c.ThumbRel
		if rel == "" {
			rel = c.SpriteRel
		}
		if rel == "" {
			return nil, false
		}
		data, err := os.ReadFile(filepath.Join(m.cacheRoot(), rel))
		if err != nil || len(data) == 0 || len(data) > 4<<20 {
			return nil, false
		}
		return &LLMImage{
			MediaType:  "image/jpeg",
			Base64Data: base64.StdEncoding.EncodeToString(data),
		}, true
	}
	if img, ok := readCached(); ok {
		return img, nil
	}
	if _, err := m.probeAndCacheAsset(ctx, a, ""); err == nil {
		if img, ok := readCached(); ok {
			return img, nil
		}
	}
	return nil, nil
}

func extractJSONObject(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.Index(s, "```"); idx >= 0 {
		s = s[idx+3:]
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
		if end := strings.Index(s, "```"); end >= 0 {
			s = s[:end]
		}
	}
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return strings.TrimSpace(s)
}

func (m *Module) runAITagForAsset(ctx context.Context, a Asset, apply bool) (AITagSuggestion, *AssetView, error) {
	if m.AI == nil || !m.AI.Configured() {
		return AITagSuggestion{}, nil, ErrAINotConfigured
	}

	tags, _ := m.st.ListAssetTags()
	existingNames := make([]string, 0, len(tags))
	tagByNorm := map[string]AssetTag{}
	for _, t := range tags {
		existingNames = append(existingNames, t.Name)
		tagByNorm[strings.ToLower(strings.TrimSpace(t.Name))] = t
	}

	imgPart, _ := m.loadVisionImage(ctx, a)

	var prompt strings.Builder
	prompt.WriteString("你是多媒体素材库的专业视觉编目助手。请根据提供的画面（如有）与素材元信息，输出严格 JSON 对象，不要包含任何额外解释：\n")
	prompt.WriteString(`{"existing_tags":["从已有标签列表中挑选最匹配的标签名"],"new_tags":["最多 4 个简洁的中文新标签"],"summary":"1-2句中文画面/内容描述，便于自然语言搜索","ocr_text":"画面中清晰可见的关键文字，无则留空","mood":"情绪氛围词（如 科技/温暖/紧张/治愈）","scene":"场景词（如 城市夜景/桌面特写/人像/抽象背景）"}`)
	prompt.WriteString("\n\n")
	fmt.Fprintf(&prompt, "素材标题：%s\n文件名：%s\n类型：%s\n", a.Title, a.Filename, a.Kind)
	if a.Width > 0 && a.Height > 0 {
		fmt.Fprintf(&prompt, "分辨率：%dx%d (%s)\n", a.Width, a.Height, a.AspectRatio)
	}
	if a.DurationMs > 0 {
		fmt.Fprintf(&prompt, "时长：%s\n", formatTimecodeMs(a.DurationMs))
	}
	if a.Note != "" {
		fmt.Fprintf(&prompt, "用户备注：%s\n", a.Note)
	}
	if len(existingNames) > 0 {
		fmt.Fprintf(&prompt, "已有标签库（优先从中匹配）：%s\n", strings.Join(existingNames, "、"))
	}

	msg := LLMMessage{Role: "user", Content: prompt.String()}
	if imgPart != nil {
		msg.Images = []LLMImage{*imgPart}
	}

	callCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	res, err := m.AI.Stream(callCtx, LLMRequest{
		System:    "You output strict valid JSON only. Use Simplified Chinese for descriptions and tags.",
		Messages:  []LLMMessage{msg},
		MaxTokens: 1024,
	}, func(string) {})
	if err != nil {
		return AITagSuggestion{}, nil, err
	}

	var parsed struct {
		ExistingTags []string `json:"existing_tags"`
		NewTags      []string `json:"new_tags"`
		Summary      string   `json:"summary"`
		OCRText      string   `json:"ocr_text"`
		Mood         string   `json:"mood"`
		Scene        string   `json:"scene"`
	}
	clean := extractJSONObject(res.Text)
	if err := json.Unmarshal([]byte(clean), &parsed); err != nil {
		return AITagSuggestion{}, nil, fmt.Errorf("AI 返回格式解析失败: %w", err)
	}

	// Reconcile existing vs new tags deterministically against the current tag list.
	var matchedNames []string
	var matchedIDs []string
	var newTags []string
	seenID := map[string]bool{}
	seenNew := map[string]bool{}

	for _, raw := range append(parsed.ExistingTags, parsed.NewTags...) {
		name := strings.TrimSpace(strings.TrimPrefix(raw, "#"))
		if name == "" || len([]rune(name)) > 24 {
			continue
		}
		norm := strings.ToLower(name)
		if t, ok := tagByNorm[norm]; ok {
			if !seenID[t.ID] {
				seenID[t.ID] = true
				matchedNames = append(matchedNames, t.Name)
				matchedIDs = append(matchedIDs, t.ID)
			}
		} else if !seenNew[norm] {
			seenNew[norm] = true
			newTags = append(newTags, name)
		}
	}
	if len(newTags) > 6 {
		newTags = newTags[:6]
	}

	sug := AITagSuggestion{
		AssetID:       a.ID,
		ExistingTags:  matchedNames,
		ExistingIDs:   matchedIDs,
		NewTags:       newTags,
		Summary:       strings.TrimSpace(parsed.Summary),
		OCRText:       strings.TrimSpace(parsed.OCRText),
		Mood:          strings.TrimSpace(parsed.Mood),
		Scene:         strings.TrimSpace(parsed.Scene),
		Model:         res.Model,
		UsedVisionImg: imgPart != nil,
	}

	if !apply {
		return sug, nil, nil
	}

	// Apply immediately (used by batch-ai-tag or direct apply=true): create new tags + merge tag_ids + save ai_summary & ai_ocr.
	finalTagIDs := append([]string{}, a.TagIDs...)
	finalTagIDs = append(finalTagIDs, matchedIDs...)
	for _, name := range newTags {
		if created, cErr := m.st.CreateAssetTag(name, "", "", 0); cErr == nil {
			finalTagIDs = append(finalTagIDs, created.ID)
		}
	}
	summary := sug.Summary
	ocr := sug.OCRText
	updated, err := m.st.UpdateAsset(a.ID, AssetPatch{
		AISummary: &summary,
		AIOCR:     &ocr,
		TagIDs:    &finalTagIDs,
	})
	if err != nil {
		return sug, nil, err
	}
	sug.Applied = true
	src, _ := m.st.GetAssetSource(updated.SourceID, false)
	v := m.decorateAsset(updated, src)
	return sug, &v, nil
}

func (m *Module) handleAITagItem(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		Apply bool `json:"apply"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	a, err := m.st.GetAsset(id)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("素材不存在"))
		return
	}
	sug, view, err := m.runAITagForAsset(r.Context(), a, req.Apply)
	if err != nil {
		code := http.StatusBadGateway
		if errors.Is(err, ErrAINotConfigured) {
			code = http.StatusPreconditionFailed
		}
		httpx.WriteErr(w, code, err)
		return
	}
	if req.Apply {
		m.changed("AI 视觉打标「" + a.Title + "」")
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"suggestion": sug,
		"item":       view,
	})
}

func (m *Module) handleBatchAITag(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs   []string `json:"ids"`
		Apply *bool    `json:"apply"` // default true for batch
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if len(req.IDs) == 0 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请选择要识别的素材"))
		return
	}
	if len(req.IDs) > 20 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("单次批量 AI 识别最多支持 20 项，请分批触发"))
		return
	}
	if m.AI == nil || !m.AI.Configured() {
		httpx.WriteErr(w, http.StatusPreconditionFailed, ErrAINotConfigured)
		return
	}
	apply := true
	if req.Apply != nil {
		apply = *req.Apply
	}

	type batchItemRes struct {
		AssetID    string           `json:"asset_id"`
		OK         bool             `json:"ok"`
		Error      string           `json:"error,omitempty"`
		Suggestion *AITagSuggestion `json:"suggestion,omitempty"`
	}
	out := make([]batchItemRes, 0, len(req.IDs))
	succeeded := 0
	for _, id := range req.IDs {
		a, err := m.st.GetAsset(id)
		if err != nil {
			out = append(out, batchItemRes{AssetID: id, OK: false, Error: "素材不存在"})
			continue
		}
		sug, _, err := m.runAITagForAsset(r.Context(), a, apply)
		if err != nil {
			out = append(out, batchItemRes{AssetID: id, OK: false, Error: err.Error()})
			continue
		}
		succeeded++
		sCopy := sug
		out = append(out, batchItemRes{AssetID: id, OK: true, Suggestion: &sCopy})
	}
	if succeeded > 0 && apply {
		m.changed(fmt.Sprintf("批量 AI 识别完成（%d/%d）", succeeded, len(req.IDs)))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"succeeded": succeeded,
		"total":     len(req.IDs),
		"results":   out,
	})
}
