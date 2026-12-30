// 路线包只传输受限 JSON，禁用外部地址、附件通道和路径解释。交换文件、预览与许可均为临时数据，不写入同步或备份。
package practice

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/tp-life/workbench/syncer"
)

// AppendRouteRevision 接收导入或撤销修订，返回校验、保存或登记失败。写事务已覆盖预检至提交，主键防止并发重放。
// 独立目标会在撤销时带上前后两份内容，写入前须确保将来可以同步该反向修订。
func (s *Store) AppendRouteRevision(r domain.Revision) error {
	if s.tx == nil || r.RouteImport == nil && r.RouteUndo == "" {
		return errors.New("缺少路线交换事务或来源")
	}
	if err := r.ValidateRouteReceipt(); err != nil {
		return err
	}
	if r.RouteImport != nil {
		raw, err := json.Marshal(r)
		if err != nil {
			return err
		}
		if len(raw) > syncer.MaxEntityPayloadBytes-1024 || r.Before == nil && len(raw) > syncer.MaxEntityPayloadBytes/2-1024 {
			return domain.ExchangeIssue("目标过大，无法保留撤销空间")
		}
	}
	if err := s.insertRevision(r); err != nil {
		return err
	}
	kind, id := goalKeys(r)
	s.recordSyncChange(kind, id, false)
	return s.intentErr
}

// routeRequest 仅接收本次选择和纯文本。客户端没有直接提交旧目标快照、成绩或持久化标识的入口。
type routeRequest struct {
	Action   string                       `json:"action"`
	Document string                       `json:"document"`
	Scope    []application.RouteSelection `json:"scope"`
	Choices  []domain.RouteChoice         `json:"choices"`
	Undo     application.RouteSelection   `json:"undo"`
	Confirm  bool                         `json:"confirm"`
}

// decodeRoutePack 接收 UTF-8 文件文本，返回已核对的清单或格式错误。在写事务开始前拒绝未知字段、尾随数据和超限文件。
func decodeRoutePack(doc string) (domain.RoutePack, error) {
	var pack domain.RoutePack
	if len(doc) > 2<<20 || !utf8.ValidString(doc) {
		return pack, domain.ExchangeIssue("路线包须为 2 MB 以内的 UTF-8 文件")
	}
	d := json.NewDecoder(strings.NewReader(doc))
	d.DisallowUnknownFields()
	if d.Decode(&pack) != nil || d.Decode(new(any)) != io.EOF {
		return pack, domain.ExchangeIssue("无法读取路线包，请使用完整的 JSON 文件")
	}
	return pack, pack.CheckManifest()
}

// handleRouteExchange 接收响应与请求，无返回值。身份失效返回拒绝，格式或并发问题提示重新预检，事务失败不对外披露文件与底层路径。
func (m *Module) handleRouteExchange(w http.ResponseWriter, r *http.Request) {
	if m.studyPrivateAccess(w, r) == "" {
		return
	}
	var req routeRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 5<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || len(req.Scope) > 20 || len(req.Choices) > 20 {
		writeJSON(w, 400, map[string]string{"error": "请检查路线文件大小和操作范围"})
		return
	}
	write := req.Action == "import" || req.Action == "undo"
	if write && !req.Confirm {
		writeJSON(w, 400, map[string]string{"error": "请确认路线操作"})
		return
	}
	var pack domain.RoutePack
	var result application.RouteResult
	var err error
	if req.Action == "preview" || req.Action == "import" {
		pack, err = decodeRoutePack(req.Document)
	}
	// run 接收绑定单个事务的仓储，返回操作结果或错误。只读预览不初始化复习配置，也不会产生同步意图。
	run := func(unit *Store) (application.RouteResult, error) {
		return application.ExchangeRoutes(unit, req.Action, pack, req.Scope, req.Choices, req.Undo)
	}
	if err == nil {
		if write {
			result, err = localWrite(m.Store, run)
		} else {
			var tx *sql.Tx
			tx, err = m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
			if err == nil {
				defer tx.Rollback()
				result, err = run(&Store{wb: m.Store.wb, tx: tx})
			}
		}
	}
	if err == nil && req.Action == "export" {
		var data []byte
		data, err = json.Marshal(result.Pack)
		if len(data) > 2<<20 {
			err = domain.ExchangeIssue("路线包超过 2 MB，请减少选择后分批导出")
		}
	}
	if err != nil {
		var issue domain.ExchangeIssue
		if errors.As(err, &issue) {
			writeJSON(w, 409, map[string]string{"error": issue.Error()})
		} else {
			writeJSON(w, 503, map[string]string{"error": "暂时无法核对路线，请保留原选择重试"})
		}
		return
	}
	if result.Saved > 0 {
		m.emitChanged()
	}
	writeJSON(w, 200, result)
}
