// 系统设计自练与岗位复盘共享面试隐私开关。每次保存都是独立历史，不向模型、笔记或评分系统派发内容。
package practice

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"dashbord/modules/practice/domain"
)

// handleDesignReview 接收响应写入器和请求，无返回值。仅处理主动确认的推演，拒绝过期授权、不明字段与超限正文。
func (m *Module) handleDesignReview(w http.ResponseWriter, r *http.Request) {
	if m.studyPrivateAccess(w, r) == "" {
		return
	}
	var in struct {
		domain.DesignReview
		Sync   *bool `json:"sync"`
		Backup *bool `json:"backup"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 160<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF || in.Sync == nil || in.Backup == nil {
		writeJSON(w, 400, map[string]string{"error": "推演字段或长度无效"})
		return
	}
	if err := in.Validate(); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if !m.checkReviewAccess(w, *in.Sync, *in.Backup) {
		return
	}
	report, err := json.Marshal(in.Plan)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "无法保存当前推演"})
		return
	}
	now := m.now().UTC().Truncate(time.Second)
	iv := PracticeInterview{ID: in.ID, Kind: "architecture", Topic: in.Topic, Stage: "系统设计自练", Status: "finished", StartedAt: now, FinishedAt: &now, UpdatedAt: now.Unix(), Report: string(report)}
	// 回调接收事务绑定的存储，返回原记录或新记录。单事务串行核对同号重试并登记出站，避免覆盖另一份推演。
	saved, err := localWrite(m.Store, func(unit *Store) (*PracticeInterview, error) {
		old, readErr := unit.GetPracticeInterview(iv.ID)
		if readErr == nil {
			if old.Kind == iv.Kind && old.Topic == iv.Topic && old.Report == iv.Report {
				return old, nil
			}
			return nil, errors.New("该编号已用于其他记录，请在历史中核对")
		}
		if !errors.Is(readErr, ErrNotFound) {
			return nil, readErr
		}
		if err := unit.SyncUpsertPracticeInterview(iv); err != nil {
			return nil, err
		}
		unit.recordSyncChange("interview", iv.ID, false)
		return unit.GetPracticeInterview(iv.ID)
	})
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, 200, saved)
}
