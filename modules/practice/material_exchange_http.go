// 资料交换只接受面板明确发送的文本与字段选择。只在内存读取受限工作簿，不加载附件或外部链接，不将预览、文件名、授权和错误内容写入日志。
package practice

import (
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
)

// exchangeRequest 将用户提供的文件与本机动作分开。文件内不能指定合并目标、批次动作或授予写权限。
type exchangeRequest struct {
	Action   string                      `json:"action"`
	Format   string                      `json:"format"`
	Scope    []application.ShareMaterial `json:"scope"`
	Document string                      `json:"document"`
	Mapping  map[string]int              `json:"mapping"`
	Choices  []domain.MaterialChoice     `json:"choices"`
	Digest   string                      `json:"digest"`
	Batch    string                      `json:"batch"`
	Confirm  bool                        `json:"confirm"`
}

// exchangeResponse 包含业务回执或供用户查看的导出内容，列下标从零开始，未映射字段不进入书目。
type exchangeResponse struct {
	application.ExchangeResult
	Document string         `json:"document,omitempty"`
	Display  string         `json:"display,omitempty"`
	Headers  []string       `json:"headers,omitempty"`
	Mapping  map[string]int `json:"mapping,omitempty"`
}

// readPack 接收预检或确认请求，返回明确格式的书目、逐行问题、CSV 映射和错误。版本或摘要错误时不降级为更宽松的解析器。
func readPack(req exchangeRequest) ([]domain.PublicMaterial, map[int]string, exchangeResponse, error) {
	var resp exchangeResponse
	text := strings.TrimPrefix(req.Document, "\ufeff")
	if req.Format != "xlsx" && len(req.Document) > 1<<20 || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return nil, nil, resp, domain.ExchangeIssue("请选择 1 MiB 以内的 UTF-8 文本")
	}
	var items []domain.PublicMaterial
	issues := map[int]string{}
	switch req.Format {
	case "csv", "md", "xlsx":
		var err error
		if req.Format == "md" {
			text, err = readMarkdownTable(text)
		}
		if req.Format == "xlsx" {
			text, err = readWorkbook(text)
		}
		if err != nil {
			return nil, nil, resp, err
		}
		resp.Headers, resp.Mapping, items, issues, err = readMaterialCSV(text, req.Mapping)
		if err != nil {
			return nil, nil, resp, err
		}
	case "json":
		var pack domain.MaterialPack
		d := json.NewDecoder(strings.NewReader(text))
		d.DisallowUnknownFields()
		if d.Decode(&pack) != nil || d.Decode(new(any)) != io.EOF {
			return nil, nil, resp, domain.ExchangeIssue("请核对资料包 JSON，不能包含附件、历史或未知字段")
		}
		if err := pack.CheckManifest(); err != nil {
			return nil, nil, resp, err
		}
		items = pack.Items
	default:
		return nil, nil, resp, domain.ExchangeIssue("请选择 JSON、CSV、Markdown 或 XLSX")
	}
	for i, item := range items {
		if err := validateMaterialURL(item.Source.URL); err != nil {
			issues[i] = err.Error()
		}
	}
	return items, issues, resp, nil
}

// exportMaterials 接收只读工作单元及导出请求，返回可下载文本或范围、编码与容量错误。输出须能由同一入口重新读取。
func exportMaterials(s *Store, req exchangeRequest) (exchangeResponse, error) {
	var resp exchangeResponse
	pack, err := application.ShareMaterials(s, req.Scope)
	if err != nil {
		return resp, err
	}
	switch req.Format {
	case "json":
		raw, e := json.MarshalIndent(pack, "", "  ")
		if e != nil {
			return resp, e
		}
		resp.Document = string(raw)
	case "csv", "md", "xlsx":
		resp.Document, err = materialCSV(pack)
		if err != nil {
			return resp, err
		}
		if len(resp.Document) > 1<<20 {
			return exchangeResponse{}, domain.ExchangeIssue("表格超过 1 MiB，请分批选择")
		}
		if req.Format != "csv" {
			// 共用同一套列顺序与公式保护。工作簿二进制不能直接预览，另返回同一份表格的可读文字。
			rows, e := csv.NewReader(strings.NewReader(strings.TrimPrefix(resp.Document, "\ufeff"))).ReadAll()
			if e != nil {
				return resp, e
			}
			if req.Format == "md" {
				resp.Document = markdownTable(rows)
			} else {
				resp.Display = resp.Document
				resp.Document, err = writeWorkbook(rows)
			}
		}
	default:
		return resp, domain.ExchangeIssue("请选择 JSON、CSV、Markdown 或 XLSX")
	}
	if req.Format != "xlsx" && len(resp.Document) > 1<<20 {
		return exchangeResponse{}, domain.ExchangeIssue("导出超过 1 MiB，请分批选择")
	}
	return resp, err
}

// handleMaterialExchange 接收 HTTP 响应流和请求，无返回值。只读操作使用独立快照，确认与撤销在写事务内重读目标并验证预览。
// 写入中断后保留用户输入供原样重发。提交前不广播消息，重放回执不重复触发刷新。
func (m *Module) handleMaterialExchange(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req exchangeRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 7<<20))
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF || len(req.Choices) > 200 || len(req.Scope) > 200 {
		writeJSON(w, 400, map[string]string{"error": "请检查文件大小和请求字段"})
		return
	}
	// 工作簿样例只包含固定教学数据，不需要读取用户资料或开启数据库事务。
	if req.Action == "example" && req.Format == "xlsx" {
		doc, err := writeWorkbook([][]string{{"title", "subject", "format", "tags", "edition", "page"}, {"并发入门", "Go", "book", "并发,通道", "第二版", "13"}})
		if err != nil {
			writeJSON(w, 503, map[string]string{"error": "暂时无法生成工作簿示例"})
			return
		}
		writeJSON(w, 200, exchangeResponse{Document: doc})
		return
	}
	write := req.Action == "import" || req.Action == "undo"
	if write && !req.Confirm {
		writeJSON(w, 400, map[string]string{"error": "请先确认资料操作范围"})
		return
	}
	var resp exchangeResponse
	var items []domain.PublicMaterial
	var issues map[int]string
	var err error
	if req.Action == "preview" || req.Action == "import" {
		items, issues, resp, err = readPack(req)
	}
	// run 接收当前事务仓储，返回预检、批次或导出数据及错误。解析文件在事务外完成，减少其他用户等待写锁的时间。
	run := func(unit *Store) (exchangeResponse, error) {
		if req.Action == "export" {
			return exportMaterials(unit, req)
		}
		result, e := application.ExchangeMaterials(unit, req.Action, items, issues, req.Choices, req.Digest, req.Batch)
		resp.ExchangeResult = result
		return resp, e
	}
	if err == nil {
		if write {
			resp, err = localWrite(m.Store, run)
		} else {
			var tx *sql.Tx
			tx, err = m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
			if err == nil {
				defer tx.Rollback()
				resp, err = run(&Store{wb: m.Store.wb, tx: tx})
			}
		}
	}
	if err != nil {
		var public domain.ExchangeIssue
		if errors.As(err, &public) {
			writeJSON(w, 409, map[string]string{"error": public.Error()})
		} else {
			writeJSON(w, 503, map[string]string{"error": "暂时无法核对资料，请保留原选择并重试"})
		}
		return
	}
	if write && !resp.Replayed {
		m.emitChanged()
	}
	writeJSON(w, 200, resp)
}
