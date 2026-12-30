// 卡片交换协议。解析外部数据在业务事务外进行，预检只读，确认操作固定到服务端重新计算的预览。
package practice

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
)

// cardPackRequest 内的动作、目标与勾选只来自页面，文件本身无权确认、改派或撤销。
type cardPackRequest struct {
	Action  string            `json:"action"`
	Format  string            `json:"format"`
	Deck    string            `json:"deck_id"`
	Text    string            `json:"text"`
	Digest  string            `json:"digest"`
	Batch   string            `json:"batch"`
	Mapping *cardColumns      `json:"mapping"`
	Picks   []domain.CardPick `json:"picks"`
	IDs     []string          `json:"ids"`
	Confirm bool              `json:"confirm"`
}

// cardPackResponse 提供单次预检、操作回执或导出预览。媒体仅返回数量，不向页面传递外部链接。
type cardPackResponse struct {
	application.CardExchangeResult
	Mapping  *cardColumns          `json:"mapping,omitempty"`
	Media    int                   `json:"media,omitempty"`
	Document string                `json:"document,omitempty"`
	Items    []domain.PortableCard `json:"items,omitempty"`
}

// parseCardPack 接收请求上下文和用户指定格式，返回笔记、预览元信息与格式错误，不回退到其他解析方式。
func parseCardPack(ctx context.Context, req cardPackRequest) ([]domain.IncomingCard, cardPackResponse, error) {
	var items []domain.IncomingCard
	var out cardPackResponse
	var err error
	switch req.Format {
	case "markdown":
		if len(req.Text) > 2<<20 || strings.ContainsRune(req.Text, 0) {
			return nil, out, domain.ExchangeIssue("请选择 2 MiB 以内的 Markdown 文本")
		}
		for _, c := range ParseCardsMarkdown(req.Text) {
			item := domain.IncomingCard{PortableCard: domain.PortableCard{Kind: c.Kind, Tags: c.Tags}}
			item.Front = plainCardField(c.Front, false, &item.Media)
			item.Back = plainCardField(c.Back, false, &item.Media)
			items = append(items, item)
		}
	case "tsv":
		var columns cardColumns
		items, columns, err = parseCardTSV(req.Text, req.Mapping)
		out.Mapping = &columns
	case "apkg":
		items, out.Media, err = readAnki(ctx, req.Text, req.Mapping)
		out.Mapping = req.Mapping
	default:
		err = domain.ExchangeIssue("请选择 Markdown、TSV 或 Anki 卡包")
	}
	if err == nil && len(items) == 0 {
		err = domain.ExchangeIssue("没有识别出卡片，请检查格式和分隔符")
	}
	return items, out, err
}

// cardExport 接收上下文、只读事务和选择，返回同一版本的公开预览和下载内容或范围错误。禁止通过外部编号获取面试卡。
func cardExport(ctx context.Context, s *Store, req cardPackRequest) (cardPackResponse, error) {
	var out cardPackResponse
	if len(req.IDs) == 0 || len(req.IDs) > 500 {
		return out, domain.ExchangeIssue("请选择 1 至 500 张普通卡片")
	}
	var cards []PracticeCard
	seen := map[string]bool{}
	size := 0
	for _, id := range req.IDs {
		c, err := s.GetPracticeCard(id)
		if err != nil || seen[id] || c.SourceKind == "interview" || c.Status == "withdrawn" {
			return out, domain.ExchangeIssue("所选范围含不可用或重复的卡片，请重新选择")
		}
		seen[id] = true
		size += len(c.Front) + len(c.Back) + len(strings.Join(c.Tags, " "))
		if size > 2<<20 {
			return out, domain.ExchangeIssue("所选文字超过 2 MiB，请分批导出")
		}
		cards = append(cards, *c)
		out.Items = append(out.Items, portableCard(*c))
	}
	switch req.Format {
	case "markdown":
		out.Document = ExportCardsMarkdown(cards)
	case "tsv":
		out.Document = ExportCardsAnkiTSV(cards)
	case "apkg":
		raw, err := writeAnki(ctx, cards)
		if err != nil {
			return out, err
		}
		out.Document = base64.StdEncoding.EncodeToString(raw)
	default:
		return out, domain.ExchangeIssue("未知导出格式")
	}
	if req.Format != "apkg" && len(out.Document) > 2<<20 {
		return out, domain.ExchangeIssue("转义后文字超过 2 MiB，请分批导出")
	}
	return out, nil
}

// handleCardExchange 接收响应流与请求，无返回值。旧版导入入口也必须先预览，缺少确认时不再逐行写入。
// 上传、预览、字段选择均不落库。失败不回传数据库错误、文件名或未授权的原文。
func (m *Module) handleCardExchange(w http.ResponseWriter, r *http.Request) {
	// 后台只读预检带入原工作区身份。先核对再解析文件或获取数据库连接，避免切换账号后读取其他人的卡片及评分。
	if r.Header.Values("X-Practice-Scope") != nil && m.studyPrivateAccess(w, r) == "" {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var req cardPackRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 24<<20))
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF || len(req.Picks) > 500 || len(req.IDs) > 500 {
		writeJSON(w, 400, map[string]string{"error": "请核对卡包文件大小及请求内容"})
		return
	}
	if req.Action == "" {
		writeJSON(w, 409, map[string]string{"error": "请刷新页面，在知识卡片中预检后确认导入"})
		return
	}
	write := req.Action == "import" || req.Action == "undo"
	if write && !req.Confirm {
		writeJSON(w, 400, map[string]string{"error": "请先确认卡片操作范围"})
		return
	}
	var items []domain.IncomingCard
	var out cardPackResponse
	var err error
	if req.Action == "import" || req.Action == "preview" {
		if req.Deck == "" {
			req.Deck = DefaultPracticeDeckID
		}
		items, out, err = parseCardPack(r.Context(), req)
	} else {
		req.Deck = ""
	}
	// run 接收单次请求的事务仓储，返回可见结果或错误。实际写入时重新核对所有受影响卡的版本。
	run := func(s *Store) (cardPackResponse, error) {
		if req.Action == "export" {
			return cardExport(r.Context(), s, req)
		}
		result, err := application.ExchangeCards(s, req.Action, req.Deck, req.Digest, req.Batch, items, req.Picks)
		out.CardExchangeResult = result
		return out, err
	}
	if err == nil {
		if write {
			out, err = localWrite(m.Store, run)
		} else {
			var tx *sql.Tx
			tx, err = m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
			if err == nil {
				defer tx.Rollback()
				out, err = run(&Store{wb: m.Store.wb, tx: tx})
			}
		}
	}
	if err != nil {
		var issue domain.ExchangeIssue
		if errors.As(err, &issue) {
			writeJSON(w, 409, map[string]string{"error": issue.Error()})
		} else {
			writeJSON(w, 503, map[string]string{"error": "卡片操作未完成，请保留输入并重试"})
		}
		return
	}
	if write && !out.Replayed {
		m.emitChanged()
	}
	writeJSON(w, 200, out)
}
