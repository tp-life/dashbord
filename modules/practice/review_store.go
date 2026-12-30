// 策略存储适配器。修订、原参数和事件范围随学习模块同步，排期和预测均可重建，不落库。
package practice

import (
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"time"

	"github.com/google/uuid"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// reviewRevision 是全局策略的不可变保护副本。范围只记录普通评分的摘要，避免通过计数泄露面试活动。
type reviewRevision struct {
	ID     string               `json:"id"`
	Seq    int64                `json:"seq"`
	Scope  string               `json:"scope"`
	Parent string               `json:"parent,omitempty"`
	Before *domain.ReviewPolicy `json:"before,omitempty"`
	Policy domain.ReviewPolicy  `json:"policy"`
	At     int64                `json:"at,omitempty"`
	Range  *reviewRange         `json:"range,omitempty"`
}

// reviewRange 标明切换时参与核对的公开事件，在回退时只用于解释，绝不作为截断后续评分的边界。
type reviewRange struct {
	Count  int    `json:"count"`
	First  int64  `json:"first"`
	Last   int64  `json:"last"`
	Digest string `json:"digest"`
}

// initialReview 接收是否明确为新档案 fresh（bool），返回跨端一致的初始策略，无错误。并发初始化按键排序优先保护旧用户。
func initialReview(fresh bool) reviewRevision {
	p := domain.DefaultPolicy(fresh)
	return reviewRevision{ID: "initial-" + p.Algorithm, Policy: p, Scope: "all"}
}

// validate 无参数，返回版本、身份或保护副本错误。禁止任意高序号的无前置修订或未知参数进入排期。
func (r reviewRevision) validate() error {
	if r.Seq == 0 && reflect.DeepEqual(r, initialReview(r.Policy.Algorithm == "fsrs")) {
		return nil
	}
	if r.Scope != "all" || r.Seq < 1 || r.Seq > 1<<52 || uuid.Validate(r.ID) != nil || r.Parent == r.ID ||
		(r.Seq == 1 && r.Parent != "initial-fsrs" && r.Parent != "initial-sm2") || (r.Seq > 1 && uuid.Validate(r.Parent) != nil) ||
		r.At <= 0 || r.Before == nil || r.Before.Validate() != nil || r.Range == nil || r.Range.Count < 0 || r.Range.First > r.Range.Last || len(r.Range.Digest) != 64 {
		return errors.New("复习策略修订缺少有效的保护副本")
	}
	return r.Policy.Validate()
}

// reviewEnvironment 描述事务外只读的宿主基线。内核配置和设备状态只用于判断，不复制到学习快照。
type reviewEnvironment struct{ legacy, syncing, ready bool }

// reviewEnv 无参数，返回旧偏好和同步开关或读取错误。读取原始配置避免预览时触发宿主自动创建设备编号。
func (s *Store) reviewEnv() (reviewEnvironment, error) {
	var env reviewEnvironment
	var exists bool
	if err := s.db().QueryRow("SELECT EXISTS(SELECT 1 FROM practice_review_policies)").Scan(&exists); err != nil || exists {
		return env, err
	}
	_, legacy, err := s.wb.GetSetting(practiceSettingsKey)
	if err != nil {
		return env, err
	}
	env.legacy = legacy
	raw, ok, err := s.wb.GetSealedSetting(wbstore.SyncSettingsKey)
	if err != nil || !ok || raw == "" {
		return env, err
	}
	var cfg wbstore.SyncSettings
	if err = json.Unmarshal([]byte(raw), &cfg); err != nil {
		return env, err
	}
	env.syncing = cfg.ModuleEnabled(SyncModPractice)
	if env.syncing {
		// 内核基线可区分首次拉取前的空设备和已完成空仓首次推送的用户。仅本地脏标记不能证明已完成首次同步。
		base, e := s.wb.GetSyncState(SyncModPractice, "settings", "practice")
		if e != nil {
			return env, e
		}
		env.ready = base != nil && base.BaseHash != "" && !base.Deleted
	}
	return env, nil
}

// reviewHead 接收宿主基线 env，返回生效修订、是否仍等远端配置和读取错误。事务中使用同一快照防止首写判断漂移。
func (s *Store) reviewHead(env reviewEnvironment) (reviewRevision, bool, error) {
	var r reviewRevision
	var raw string
	err := s.db().QueryRow("SELECT body FROM practice_review_policies ORDER BY seq DESC,id DESC LIMIT 1").Scan(&raw)
	if !errors.Is(err, sql.ErrNoRows) {
		if err == nil {
			err = json.Unmarshal([]byte(raw), &r)
		}
		if err == nil {
			err = r.validate()
		}
		return r, false, err
	}
	// 策略首写保留原有的历史判定范围。补充的首访提示记录不能改变已有用户的算法基线。
	var old bool
	err = s.db().QueryRow(practiceHistorySQL).Scan(&old)
	waiting := env.syncing && !env.legacy && !env.ready
	return initialReview(!env.legacy && !old && !waiting), waiting, err
}

// reviewHistory 接收可选修订号 id（string，空值读取全部），按生效规则倒序返回全部已保存策略，包含并发分支。解码或校验错误直接返回，禁止把残缺历史展示为完整记录。
// 调用者与当前策略共用只读事务，避免读取期间另一设备提交新版本导致历史与生效标记不一致。初始策略尚未落库时列表为空。
func (s *Store) reviewHistory(id string) ([]reviewRevision, error) {
	rows, err := s.db().Query("SELECT body FROM practice_review_policies WHERE ?='' OR id=? ORDER BY seq DESC,id DESC", id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	history := []reviewRevision{}
	for rows.Next() {
		var raw string
		var rev reviewRevision
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &rev); err != nil {
			return nil, err
		}
		if err := rev.validate(); err != nil {
			return nil, err
		}
		history = append(history, rev)
	}
	return history, rows.Err()
}

// insertPolicy 接收已校验修订 r，返回编码或唯一键错误。必须在调用方事务内执行，远端合入和恢复不登记回传。
func (s *Store) insertPolicy(r reviewRevision) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.db().Exec("INSERT INTO practice_review_policies(id,seq,body) VALUES(?,?,?)", r.ID, r.Seq, string(raw))
	return err
}

// freezeReview 接收事务外基线 env，返回首写错误。只在用户首次实际提交时固定默认策略，预览、取消和远端写入均不触发。
func (s *Store) freezeReview(env reviewEnvironment) error {
	r, waiting, err := s.reviewHead(env)
	if err != nil || waiting || r.Seq != 0 {
		return err
	}
	var exists bool
	if err = s.db().QueryRow("SELECT EXISTS(SELECT 1 FROM practice_review_policies)").Scan(&exists); err != nil || exists {
		return err
	}
	if err = s.insertPolicy(r); err != nil {
		return err
	}
	s.recordSyncChange("review_policy", r.ID, false)
	return nil
}

// policyRecords 接收 id（string，空表示全部），返回同步记录及查询或解码错误。按稳定顺序输出，不导出实时预测。
func (s *Store) policyRecords(id string) ([]syncer.ChangeRecord, error) {
	history, err := s.reviewHistory(id)
	if err != nil {
		return nil, err
	}
	// 历史页按最新优先展示，同步与快照沿用原来的升序，防止单纯展示变更影响导出顺序。
	var records []syncer.ChangeRecord
	for i := len(history) - 1; i >= 0; i-- {
		r := history[i]
		records = append(records, makeRec("review_policy", r.ID, r))
	}
	return records, nil
}

// applyPolicy 接收同步记录 rec，返回合入结果或版本、内容、存储错误。按不可变键取并集，乱序和重发都不依赖设备墙钟。
func (s *Store) applyPolicy(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	var r reviewRevision
	if rec.Deleted || json.Unmarshal(rec.Payload, &r) != nil || r.ID != rec.EntityID {
		return zero, errors.New("复习策略只能追加新修订")
	}
	if err := r.validate(); err != nil {
		return zero, err
	}
	h, err := syncer.CanonicalHash(r)
	if err != nil || h != rec.Hash {
		return zero, errors.New("复习策略摘要不匹配，请升级客户端")
	}
	prev, err := s.policyRecords(r.ID)
	if err != nil {
		return zero, err
	}
	if len(prev) > 0 && prev[0].Hash != h {
		return zero, errors.New("复习策略操作号冲突")
	}
	if len(prev) == 0 {
		if err = s.insertPolicy(r); err != nil {
			return zero, err
		}
	}
	return syncer.ApplyResult{Applied: true, NewHash: h, NewHLC: rec.HLC, NotifyChange: len(prev) == 0}, nil
}

// reviewTime 接收当前时刻 now，返回最近确认计划的时区下的时间或查询错误。没有计划时沿用旧时区，不随预览改动。
func (s *Store) reviewTime(now time.Time) (time.Time, error) {
	var zone string
	err := s.db().QueryRow(`SELECT json_extract(body,'$.day.zone') FROM practice_study_events WHERE json_type(body,'$.plan')='object' ORDER BY seq DESC,id DESC LIMIT 1`).Scan(&zone)
	if errors.Is(err, sql.ErrNoRows) {
		return now, nil
	}
	if err != nil {
		return now, err
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return now, err
	}
	return now.In(loc), nil
}

// settingsWire 沿用旧偏好实体，用可忽略字段声明发布者支持的策略协议，不允许用户偏好伪造本机版本。
type settingsWire struct {
	PracticeSettings
	Protocol int `json:"review_protocol"`
}

// ratingWire 在原协议上分别声明评分更正和标疑能力。旧设备仍可交换普通评分与既有策略。
type ratingWire struct {
	settingsWire
	RatingChanges int `json:"rating_changes"`
	Doubts        int `json:"review_doubts"`
}

// ratingSettings 接收当前偏好，返回包含本机能力的同步载荷，无错误。协议不能由偏好表单写入。
func ratingSettings(cfg PracticeSettings) ratingWire { return ratingWire{settingsWire{cfg, 1}, 1, 1} }

// legacyRatings 无参数，返回是否存在未声明更正能力的设备或查询错误。仅查询本机协议状态，复用当前事务。
func (s *Store) legacyRatings() (bool, error) {
	var blocked bool
	err := s.db().QueryRow("SELECT EXISTS(SELECT 1 FROM practice_review_peers WHERE rating_changes!=1)").Scan(&blocked)
	return blocked, err
}

// observeReviewPeer 接收同步记录 rec 和本机标识 local，返回协议解析或存储错误。
// 仅在远端合入事务内更新本机运行态。记录较新声明可解除旧端限制，迟到的历史日志不能使新版本倒退。
func (s *Store) observeReviewPeer(rec syncer.ChangeRecord, local string) error {
	if rec.DeviceID == "" || rec.DeviceID == local || rec.EntityType != "settings" || rec.Deleted {
		return nil
	}
	var wire ratingWire
	if err := json.Unmarshal(rec.Payload, &wire); err != nil {
		return err
	}
	var hlc string
	err := s.db().QueryRow("SELECT hlc FROM practice_review_peers WHERE device=?", rec.DeviceID).Scan(&hlc)
	if err == nil && syncer.CompareHLC(rec.HLC, hlc) <= 0 {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = s.db().Exec("INSERT OR REPLACE INTO practice_review_peers(device,hlc,compatible,rating_changes,doubts) VALUES(?,?,?,?,?)", rec.DeviceID, rec.HLC, wire.Protocol == 1, wire.Protocol == 1 && wire.RatingChanges == 1, wire.Protocol == 1 && wire.Doubts == 1)
	return err
}

// incompatibleReviewPeer 无参数，返回是否收到不兼容设备的声明及查询错误。单条只读查询，不需要额外锁。
func (s *Store) incompatibleReviewPeer() (bool, error) {
	var blocked bool
	err := s.db().QueryRow("SELECT EXISTS(SELECT 1 FROM practice_review_peers WHERE compatible=0)").Scan(&blocked)
	return blocked, err
}
