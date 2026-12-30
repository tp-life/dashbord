// 主动学习建议的应用入口。所有触发方式共享领域规则，只有后台任务可使用宿主装配的通知端口。
package practice

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
)

// AdviceNoticeV1 是学习端定义的最小通知协议，所有字段均为固定文案或学习页导航，禁止传输学习材料。
type AdviceNoticeV1 struct {
	Title, Body, URL, Tag string
}

// adviceResponse 是本次检查结果。本机授权和通道可用性分别呈现，授权不代表通道一定可以投递。
type adviceResponse struct {
	Policy    domain.AdvicePolicy `json:"policy"`
	Granted   bool                `json:"granted"`
	Available bool                `json:"available"`
	Zone      string              `json:"zone"`
	Hold      string              `json:"hold,omitempty"`
	Tips      []domain.AdviceTip  `json:"tips"`
}

// adviceContext 接收同一快照下的偏好、规划时间和首页和手动请求标志，返回可计算的学习事实或读取错误。
// 考试、休假、专注优先于行为分析，主动提示被禁止时跳过大段证据和作答历史的解析。
func (s *Store) adviceContext(p domain.AdvicePolicy, now time.Time, home, manual bool) (domain.AdviceContext, error) {
	c := domain.AdviceContext{Policy: p, Now: now}
	zone := now.Location().String()
	day := domain.Day{Date: now.Format(time.DateOnly), Zone: zone}
	if zone == "Local" || zone == "" {
		day = domain.Day{Date: now.UTC().Format(time.DateOnly), Zone: "UTC"}
	}
	breaks, err := s.BreakHistory()
	if err != nil {
		return c, err
	}
	c.Break = domain.ReplayBreaks(breaks, now, day.Zone)
	if !manual && c.Holds() != "" {
		return c, nil
	}
	if c.Drills, err = s.DrillBoard(); err != nil {
		return c, err
	}
	if c.Examining() || !manual && c.Holds() != "" {
		return c, nil
	}
	study, err := s.StudyHistory()
	if err != nil {
		return c, err
	}
	agenda, err := domain.ReplayStudy(day, study)
	if err != nil {
		return c, err
	}
	c.Sessions = agenda.Sessions
	if !manual && c.Holds() != "" {
		return c, nil
	}
	history, err := s.EvidenceHistory("")
	if err != nil {
		return c, err
	}
	if home {
		c.Evidence, err = s.attention(now, history, &c.Drills)
		if err != nil {
			return c, err
		}
	}
	// 关联主观题会在本次投影中更新状态，因此在掌握度按原始事实评估完毕后才解析人工复核。
	c.Drills.ResolveReviews(history, now)
	c.CheckEvidenceTips()
	return c, nil
}

// advice 接收上下文、展示位置与可选训练版本号，返回资格、建议或存储错误。首页是持续可见的清单，不消耗打断名额。
// 训练结束和外部通知必须原子地核对偏好、事实和流水；事务提交失败时调用方不得投递。
func (m *Module) advice(ctx context.Context, place, head string) (adviceResponse, error) {
	out := adviceResponse{Tips: []domain.AdviceTip{}, Available: m.NotifyAdviceV1 != nil && m.AdviceAvailable != nil && m.AdviceAvailable()}
	if place == "notify" && !out.Available {
		return out, nil
	}
	now := time.Now()
	if m.Now != nil {
		now = m.Now()
	}
	tx, err := m.Store.wb.DB().BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	u := &Store{wb: m.Store.wb, tx: tx}
	// 未明确授权的常态只查一行本机许可，避免空闲后台周期性重放学习历史。
	if place == "notify" {
		var anyGrant bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM practice_advice_grant)").Scan(&anyGrant); err != nil || !anyGrant {
			return out, err
		}
	}
	if now, err = u.reviewTime(now); err != nil {
		return out, err
	}
	out.Zone = now.Location().String()
	if out.Zone == "Local" {
		out.Zone = "服务所在时区"
	}
	out.Policy, out.Granted, err = u.advicePolicy()
	if err != nil || !out.Policy.Allows(place, out.Granted) {
		return out, err
	}
	c, err := u.adviceContext(out.Policy, now, head == "", place == "manual")
	if err != nil {
		return out, err
	}
	if place == "manual" {
		if c.Examining() {
			out.Hold = "限时考试中，交卷后可查看建议"
			return out, nil
		}
	} else if out.Hold = c.Holds(); out.Hold != "" {
		return out, nil
	}
	if place == "mastery" {
		out.Tips = append(out.Tips, c.Evidence...)
		return out, tx.Commit()
	}
	tips := c.Tips(head)
	if place == "finish" || place == "notify" {
		if len(tips) == 0 {
			return out, nil
		}
		next, err := u.reserveAdvice(now, c.Policy, tips)
		if err != nil || next == nil {
			return out, err
		}
		out.Tips = append(out.Tips, *next)
	} else {
		out.Tips = tips
	}
	return out, tx.Commit()
}

// adviceAction 是设置、授权和关键节点的命令。授权单独请求，不允许选择积极档的同时默认勾选。
type adviceAction struct {
	Action   string             `json:"action"`
	Rule     *domain.AdviceRule `json:"rule,omitempty"`
	Revision string             `json:"revision,omitempty"`
	Head     string             `json:"head,omitempty"`
}

// handleAdvice 接收响应写入器和已鉴权请求，无返回值。只允许枚举中的查看操作，外部投递不能从 HTTP 触发。
func (m *Module) handleAdvice(w http.ResponseWriter, r *http.Request) {
	place := r.URL.Query().Get("place")
	var cmd adviceAction
	if r.Method == http.MethodPost {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&cmd) != nil || dec.Decode(new(any)) != io.EOF {
			writeJSON(w, 400, map[string]string{"error": "请核对提醒操作"})
			return
		}
		var err error
		place = "settings"
		switch {
		case cmd.Action == "save" && cmd.Rule != nil && uuid.Validate(cmd.Rule.ID) == nil:
			err = m.Store.saveAdvice(*cmd.Rule)
		case cmd.Action == "grant" && uuid.Validate(cmd.Revision) == nil:
			if m.NotifyAdviceV1 == nil || m.AdviceAvailable == nil || !m.AdviceAvailable() {
				err = errors.New("本机通知服务未启用")
			} else {
				err = m.Store.grantAdvice(r.Context(), cmd.Revision)
			}
		case cmd.Action == "revoke":
			err = m.Store.grantAdvice(r.Context(), "")
		case cmd.Action == "finish" && uuid.Validate(cmd.Head) == nil:
			place = "finish"
		default:
			writeJSON(w, 400, map[string]string{"error": "提醒操作或版本号无效"})
			return
		}
		if err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		if place == "settings" {
			m.emitChanged()
		}
	} else if place != "home" && place != "settings" && place != "manual" {
		writeJSON(w, 400, map[string]string{"error": "请选择建议展示位置"})
		return
	}
	out, err := m.advice(r.Context(), place, cmd.Head)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "读取学习提醒失败"})
		return
	}
	writeJSON(w, 200, out)
}

// deliverAdvice 接收后台任务上下文，返回检查或投递错误。仅发送通用提示，不把知识点、错因、原题或答案交给外部渠道。
func (m *Module) deliverAdvice(ctx context.Context) error {
	out, err := m.advice(ctx, "notify", "")
	if err != nil || len(out.Tips) == 0 {
		return err
	}
	if !m.AdviceAvailable() {
		return nil
	}
	return m.NotifyAdviceV1(ctx, AdviceNoticeV1{Title: "学习提醒", Body: "有一条学习建议，可在今日计划中查看。", URL: "/#practice/today", Tag: "practice.advice.v1"})
}

// runAdvice 无参数，串行检查已授权设备，模块关闭后停止。每轮最多等待 30 秒，投递失败不立即重发，避免多通道重复到达。
func (m *Module) runAdvice() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
			_ = m.deliverAdvice(ctx)
			cancel()
		}
	}
}
