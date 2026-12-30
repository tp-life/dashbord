// 分享接口只传递本人主动选择的纯文本文件。禁止缓存、隐式发布、网络取件及文件路径解析，所有写操作绑定当前工作区与考试状态。
package practice

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
)

// shareRequest 是用户操作的唯一入口。外部文件嵌为原始文本，以便在解析前检查实际长度且不信任文件内的写入决定。
type shareRequest struct {
	Action   string               `json:"action"`
	Selected []string             `json:"selected,omitempty"`
	Document string               `json:"document,omitempty"`
	Deck     string               `json:"deck,omitempty"`
	Token    string               `json:"token,omitempty"`
	Choices  []domain.ShareChoice `json:"choices,omitempty"`
	Receipt  string               `json:"receipt,omitempty"`
}

// readShareValue 接收文件解码器和当前深度，返回单个 JSON 值的结构校验错误。逐层检查重复字段，避免不同解析器对同一文件有不同理解。
func readShareValue(d *json.Decoder, depth int) error {
	bad := domain.ExchangeIssue("分享包存在重复字段、过深嵌套或结构损坏")
	if depth > 16 {
		return bad
	}
	token, err := d.Token()
	if err != nil {
		return bad
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	fields := map[string]bool{}
	for d.More() {
		if delim == '{' {
			next, e := d.Token()
			name, valid := next.(string)
			if e != nil || !valid || name != strings.ToLower(name) || fields[name] {
				return bad
			}
			fields[name] = true
		}
		if e := readShareValue(d, depth+1); e != nil {
			return e
		}
	}
	if _, err = d.Token(); err != nil {
		return bad
	}
	return nil
}

// parseShare 接收用户选择的原始文件，返回已严格解码的清单或错误。只接受单一文档，先拒绝超限输入，再由领域核对摘要和各分类的内容。
func parseShare(doc string) (domain.SharePack, error) {
	var pack domain.SharePack
	if len(doc) == 0 || len(doc) > domain.ShareMaxBytes || !utf8.ValidString(doc) {
		return pack, domain.ExchangeIssue("请选择不超过 2 MiB 的 UTF-8 分享文件")
	}
	doc = strings.TrimPrefix(doc, "\ufeff")
	if err := readShareValue(json.NewDecoder(strings.NewReader(doc)), 0); err != nil {
		return pack, err
	}
	d := json.NewDecoder(strings.NewReader(doc))
	d.DisallowUnknownFields()
	if d.Decode(&pack) != nil || d.Decode(new(any)) != io.EOF {
		return pack, domain.ExchangeIssue("分享文件格式不正确，不接受额外字段、私有历史或拼接清单")
	}
	return pack, nil
}

// sharePage 接收一次只读事务、工作区、用户操作和服务端时钟，返回最小选项列表或按指定内容生成的文件。列表不暴露答案。
func (s *Store) sharePage(scope string, cmd shareRequest, now time.Time) (any, error) {
	b, err := s.DrillBoard()
	if err != nil {
		return nil, err
	}
	if b.CheckTopicAccess(now) != nil {
		return nil, domain.ExchangeIssue("考试中或训练资料不完整，分享暂时关闭")
	}
	sources, err := application.ShareSources(s, b)
	if err != nil {
		return nil, err
	}
	if cmd.Action == "export" {
		pack, e := application.ShareExport(sources, cmd.Selected)
		if e != nil {
			return nil, e
		}
		raw, e := json.Marshal(pack)
		return map[string]string{"document": string(raw)}, e
	}
	options := []domain.ShareRow{}
	for _, i := range sources {
		r := domain.ShareRow{Kind: i.Kind, Key: i.Key, Title: i.Title(), Status: "available"}
		if i.CheckScope() != nil {
			continue
		}
		options = append(options, r)
	}
	decks, err := s.ListPracticeDecks()
	if err != nil {
		return nil, err
	}
	history, err := s.ShareReceipts("")
	if err != nil {
		return nil, err
	}
	return map[string]any{"scope": scope, "sources": options, "decks": decks, "history": history}, nil
}

// handleShare 接收 HTTP 响应和请求，无返回值。慢速上传、文件解析与结构检查均在事务之前，任何错误都不发布刷新事件。
func (m *Module) handleShare(w http.ResponseWriter, r *http.Request) {
	scope := m.studyPrivateAccess(w, r)
	if scope == "" {
		return
	}
	var cmd shareRequest
	var in application.ShareImport
	if r.Method == http.MethodPost {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 6<<20))
		d.DisallowUnknownFields()
		if d.Decode(&cmd) != nil || d.Decode(new(any)) != io.EOF || len(cmd.Selected) > 50 || len(cmd.Choices) > 50 || len(cmd.Deck) > 128 {
			writeJSON(w, 400, map[string]string{"error": "请检查文件大小、字段和选项数量"})
			return
		}
		// 停用分享后仍允许撤销和查看已导入批次，用户不能因此失去恢复保护点。
		if cmd.Action != "undo" && m.disabled.reject(w, "share") {
			return
		}
		switch cmd.Action {
		case "export", "undo":
		case "preview", "import":
			p, err := parseShare(cmd.Document)
			if err != nil {
				writeJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			// 同一包可包含多种内容。分享仍开放但学科模板关闭时，允许预览并显式跳过模板。
			// 在进入写事务前整包拒绝违规选择，避免留下部分内容。选择的键与位置仍由用例复验。
			if cmd.Action == "import" && m.disabled["subjects"] {
				for i, item := range p.Items {
					if item.Subject != nil && (i >= len(cmd.Choices) || cmd.Choices[i].Mode != "skip") {
						writeJSON(w, 409, map[string]string{"error": "本机已停用学科模板，请跳过模板后再导入。"})
						return
					}
				}
			}
			in = application.ShareImport{Pack: p, Deck: cmd.Deck, Choices: cmd.Choices, Token: cmd.Token}
		default:
			writeJSON(w, 400, map[string]string{"error": "请选择有效的分享操作"})
			return
		}
	}
	// 只读预检和导出均在一个一致快照内完成。写入不能沿用预览快照，需在事务中重新检查权限及所有合并候选。
	var out any
	var err error
	now := m.now()
	if cmd.Action == "import" || cmd.Action == "undo" {
		// 写入回调接收同一事务端口，返回批次回执或中止原因。任一分类失败时 SQLite 回滚原生保护点、所有内容和同步意图。
		var result application.ShareResult
		result, err = localWrite(m.Store, func(s *Store) (application.ShareResult, error) {
			if cmd.Action == "undo" {
				return application.UndoShare(s, cmd.Receipt, now)
			}
			return application.ImportShare(s, in, true, now)
		})
		out = result
		if err == nil && !result.Replayed {
			m.emitChanged()
		}
	} else {
		tx, e := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
		if e != nil {
			writeJSON(w, 503, map[string]string{"error": "无法打开分享预览"})
			return
		}
		defer tx.Rollback()
		unit := &Store{wb: m.Store.wb, tx: tx}
		if cmd.Action == "preview" {
			out, err = application.ImportShare(unit, in, false, now)
		} else {
			out, err = unit.sharePage(scope, cmd, now)
		}
		if err == nil {
			err = tx.Commit()
		}
	}
	if err != nil {
		var issue domain.ExchangeIssue
		var failed *application.PackWriteError
		if errors.As(err, &issue) || errors.As(err, &failed) {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 503, map[string]string{"error": "分享处理未完成，请刷新核对保护点后重试"})
		return
	}
	writeJSON(w, 200, out)
}
