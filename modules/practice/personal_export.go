// 个人数据导出复用学习模块已有归档投影。文件仅供本人阅读，不提供导入、同步或恢复入口。
package practice

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"dashbord/modules/practice/domain"
	"github.com/tp-life/workbench/syncer"
)

// personalRequest 将本次选择与已核对的预览分开。请求不得包含原文、指定用户或可由客户端替换的服务端权限。
type personalRequest struct {
	Selected domain.PersonalSelection `json:"selected"`
	Preview  string                   `json:"preview"`
	Reviewed bool                     `json:"reviewed"`
}

// personalRow 只带业务编号、类别及规范化内容。避免泄露同步基线、设备标识和本机执行状态。
type personalRow struct {
	Kind string          `json:"kind"`
	ID   string          `json:"id"`
	Data json.RawMessage `json:"data"`
}

// personalFile 接收已验证的记录 rows 和选择 selected，返回供浏览器原样保存的 JSON 字符串或编码错误。
// 大整数和原始正文不经过前端反序列化再编码，避免毫秒、统计值或版本编号在文件中变化。
func personalFile(rows []syncer.ChangeRecord, selected domain.PersonalSelection) (string, error) {
	items := make([]personalRow, 0, len(rows))
	for _, r := range rows {
		items = append(items, personalRow{Kind: r.EntityType, ID: r.EntityID, Data: r.Payload})
	}
	raw, err := json.Marshal(map[string]any{"format": "practice.personal.v1", "selected": selected, "records": items})
	return string(raw), err
}

// personalSnapshot 接收当前工作区 scope、HTTP 请求 r、本机面试备份许可及本次选择，返回只读快照、清单、复核摘要或错误。
// 设置旧键须在事务外读取，避免单连接宿主自锁。记忆许可、训练限制和全部正文必须在同一个事务内核对。
func (m *Module) personalSnapshot(scope string, r *http.Request, interviews bool, selected domain.PersonalSelection) ([]syncer.ChangeRecord, archiveManifest, string, error) {
	var empty archiveManifest
	cfg, err := m.Store.GetPracticeSettings()
	if err != nil {
		return nil, empty, "", err
	}
	tx, err := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, empty, "", err
	}
	defer tx.Rollback()
	s := &Store{wb: m.Store.wb, tx: tx}
	a, err := s.MemoryAccess(m.DraftOwner(r))
	if err != nil {
		return nil, empty, "", err
	}
	if err = selected.Check(domain.PersonalSelection{Interviews: interviews, Memories: a.Enabled && a.Backup}); err != nil {
		return nil, empty, "", err
	}
	board, err := s.DrillBoard()
	if err != nil {
		return nil, empty, "", err
	}
	if err = board.CheckTopicAccess(m.now()); err != nil {
		return nil, empty, "", err
	}
	if _, err = s.readPreferences(&cfg); err != nil {
		return nil, empty, "", err
	}
	rows, err := NewPracticeAdapter(s).collect(cfg, selected.Interviews)
	if err != nil {
		return nil, empty, "", err
	}
	// 未选择记忆时不读取正文。仅选择且授权有效才按备份规则投影，不使用包含全部资料的本机恢复保护副本。
	if selected.Memories {
		memory, e := s.memoryRecords("full_backup", "")
		if e != nil {
			return nil, empty, "", e
		}
		rows = append(rows, memory...)
	}
	if _, err = validateSnapshot(rows); err != nil {
		return nil, empty, "", err
	}
	manifest, err := describeArchive(rows, selected.Interviews)
	if err != nil {
		return nil, empty, "", err
	}
	// 仅用数量会漏掉同数量的改版。把工作区、每条记录摘要、目的和许可版本都纳入核对，避免切换工作区或撤权后复用预览。
	token, err := syncer.CanonicalHash(map[string]any{"purpose": "practice.personal.v1", "scope": scope, "selected": selected, "digest": manifest.Digest, "access": a.Revision, "backup": interviews})
	if err != nil {
		return nil, empty, "", err
	}
	if err = tx.Commit(); err != nil {
		return nil, empty, "", err
	}
	return rows, manifest, token, nil
}

// handlePersonalExport 接收响应器 w 和请求 r，无返回值。读取范围不取正文，预览只给出计数，下载须再次读取并比较摘要。
// 本机面试授权沿用设置互斥锁。慢速上传和写响应均在锁外，避免占用设置写入通道或持有数据库事务。
func (m *Module) handlePersonalExport(w http.ResponseWriter, r *http.Request) {
	scope := m.studyPrivateAccess(w, r)
	if scope == "" {
		return
	}
	var in personalRequest
	op := r.URL.Query().Get("op")
	if r.Method == http.MethodPost {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		d.DisallowUnknownFields()
		if (op != "preview" && op != "download") || d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
			writeJSON(w, 400, map[string]string{"error": "请选择导出范围并重新核对"})
			return
		}
		if op == "download" && (!in.Reviewed || in.Preview == "") {
			writeJSON(w, 409, map[string]string{"error": "请先核对并确认明文文件范围"})
			return
		}
	}
	result, err := m.personalResponse(scope, r, op, in)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": "资料或许可已变化、考试尚未结束或记录不完整，请重新核对后导出"})
		return
	}
	writeJSON(w, 200, result)
}

// personalResponse 接收认证范围、请求、操作名和本次选择，返回可公开给当前用户的结果或权限、快照及编码错误。
// 只在构建本次结果期间串行处理本机设置变更。拒绝使用旧清单或以缺项文件伪装成功。
func (m *Module) personalResponse(scope string, r *http.Request, op string, in personalRequest) (any, error) {
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	cfg, err := m.Store.GetPracticeLocalSettings()
	if err != nil {
		return nil, err
	}
	if r.Method == http.MethodGet {
		a, e := m.Store.MemoryAccess(m.DraftOwner(r))
		if e != nil {
			return nil, e
		}
		return map[string]any{"scope": scope, "allowed": domain.PersonalSelection{Interviews: cfg.InterviewBackup, Memories: a.Enabled && a.Backup}}, nil
	}
	rows, manifest, token, err := m.personalSnapshot(scope, r, cfg.InterviewBackup, in.Selected)
	if err != nil {
		return nil, err
	}
	if op == "preview" {
		return map[string]any{"preview": token, "counts": manifest.Counts, "total": len(rows)}, nil
	}
	if in.Preview != token {
		return nil, errors.New("个人数据导出预览已失效")
	}
	doc, err := personalFile(rows, in.Selected)
	if err != nil {
		return nil, err
	}
	return map[string]string{"document": doc}, nil
}
