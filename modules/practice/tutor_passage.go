// 导师专用划线协议。定位、自测与导师用途分开，服务端必须按已登记的来源版本逐次询问所有者，不能以旧预览作为备用原件。
package practice

import (
	"context"
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
)

// 订阅宿主公开的变更通知。事件没有稳定的划线标识，按来源保守失效，不借事件额外读取原文。
var passageEvents = []string{"books.changed", "rss.changed", "collect.changed", "notes.changed", "projects.changed", "codelab.changed"}

// onPassageChange 接收总线上下文和来源事件，返回空消息及空错误。不读取通知正文，不在日志留下标记或问题。
func (m *Module) onPassageChange(_ context.Context, event events.Event) (string, error) {
	switch event.Type {
	case "notes.changed", "projects.changed", "codelab.changed":
		m.tutorGate.InvalidatePassages(strings.TrimSuffix(event.Type, ".changed"))
	case "books.changed":
		m.tutorGate.InvalidatePassages("book")
	case "rss.changed":
		m.tutorGate.InvalidatePassages("rss")
	case "collect.changed":
		m.tutorGate.InvalidatePassages("bookmark")
	}
	return "", nil
}

// passageQuery 仅向一个来源提供已选择的标记与版本，不包括本人问题、资料标题、模型和训练数据。
type passageQuery struct {
	Mark    string `json:"mark"`
	Stamp   string `json:"stamp"`
	Purpose string `json:"purpose"`
	Line    int    `json:"line,omitempty"`
	Path    string `json:"path,omitempty"`
}

// passageText 是本次核对用的上限五百字选文，不进入持久化存储或调用日志。
type passageText struct {
	Text  string `json:"text"`
	Stamp string `json:"stamp,omitempty"`
}

var (
	bookPassage    = broker.Cap[passageQuery, passageText]("books.tutor_passage.v1")
	articlePassage = broker.Cap[passageQuery, passageText]("rss.tutor_passage.v1")
	savedPassage   = broker.Cap[passageQuery, passageText]("collect.tutor_passage.v1")
)

// passageRepository 按请求绑定当前工作区的学习仓储和公开能力。生命周期不超出该次请求，不缓存原件或授权。
type passageRepository struct {
	*Store
	module *Module
	ctx    context.Context
}

// validatePassage 接收选定的资料、版本与标记，返回书目或考试状态错误。读事务统一观察当前快照，跨模块调用前释放连接，避免单连接数据库互相等待。
func (s *passageRepository) validatePassage(p domain.TutorPassage) error {
	if p.WorkspaceExcerpt() {
		if err := p.CheckExcerpt(false); err != nil {
			return err
		}
	} else if !markID(p.Material) || p.Source.ValidateMark() != nil {
		return errors.New("请选择已登记的阅读划线")
	}
	tx, err := s.wb.DB().BeginTx(s.ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return errors.New("暂时无法核对资料")
	}
	defer tx.Rollback()
	unit := &Store{wb: s.wb, tx: tx}
	var rows []domain.MaterialRevision
	if !p.WorkspaceExcerpt() {
		rows, err = unit.MaterialRevisions(p.Material)
	}
	if err != nil {
		return errors.New("暂时无法核对资料版本")
	}
	board, err := unit.DrillBoard()
	if err != nil {
		return errors.New("暂时无法核对考试状态")
	}
	return p.CheckMaterial(rows, board, time.Now())
}

// passage 接收单条引用，返回当前原件选文，或在停用、超时、版本不符时拒绝。本次调用最多等待四秒，失败不重试，不读私有路由。
func (s *passageRepository) passage(p domain.TutorPassage) (passageText, error) {
	usage, err := p.Usage()
	if err != nil {
		return passageText{}, err
	}
	if err := s.validatePassage(p); err != nil {
		return passageText{}, err
	}
	cap := bookPassage
	switch p.Source.Format {
	case "notes", "projects", "codelab":
		cap = broker.Cap[passageQuery, passageText](p.Source.Format + ".tutor_excerpt.v1")
	case "rss":
		cap = articlePassage
	case "bookmark":
		cap = savedPassage
	}
	b := s.module.Broker
	denied := errors.New("来源不可用、版本变化或未授权，请核对原件与读取范围")
	if b == nil || !cap.Available(b) {
		return passageText{}, denied
	}
	ctx, cancel := context.WithTimeout(s.ctx, 4*time.Second)
	defer cancel()
	found, err := cap.Invoke(ctx, b, s.module.ID(), passageQuery{Mark: p.Source.Mark, Stamp: p.Source.Stamp, Purpose: usage, Path: p.Source.Path, Line: p.Source.Line})
	if err != nil || p.WorkspaceExcerpt() && (len(found.Stamp) != 64 || p.Source.Stamp != "" && found.Stamp != p.Source.Stamp) || ctx.Err() != nil || strings.TrimSpace(found.Text) == "" || utf8.RuneCountInString(found.Text) > 500 || strings.ContainsRune(found.Text, 0) {
		return passageText{}, denied
	}
	// 读取外部原件时不持有本机事务。原件返回后再检查解绑、资料编辑或开始考试，避免交付过期内容。
	if err = s.validatePassage(p); err != nil {
		return passageText{}, err
	}
	return found, nil
}

// CheckTutorPassage 接收本轮选文，返回来源或范围错误。只允许原划线的非空连续子串，删减范围后必须重新预览。
func (s *passageRepository) CheckTutorPassage(p domain.TutorPassage) error {
	if p.WorkspaceExcerpt() {
		if err := p.CheckExcerpt(true); err != nil {
			return err
		}
	}
	text, err := s.passage(p)
	if err != nil {
		return err
	}
	if strings.TrimSpace(p.Text) == "" || !strings.Contains(text.Text, p.Text) {
		return errors.New("选文不在当前原文内，请重新选择")
	}
	return nil
}

// handleTutorPassage 接收响应和按次预览请求，无返回值。主动授权后仅返回本人可检查的原文，不调用模型。格式、版本和工作区失效分别拒绝。
func (m *Module) handleTutorPassage(w http.ResponseWriter, r *http.Request) {
	if m.studyPrivateAccess(w, r) == "" {
		return
	}
	var request struct {
		Passage domain.TutorPassage `json:"passage"`
		Allow   bool                `json:"allow"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	d.DisallowUnknownFields()
	if d.Decode(&request) != nil || d.Decode(new(any)) != io.EOF || !request.Allow || request.Passage.Text != "" {
		writeJSON(w, 400, map[string]string{"error": "请按次允许读取这一条来源"})
		return
	}
	repo := passageRepository{Store: m.Store, module: m, ctx: r.Context()}
	text, err := repo.passage(request.Passage)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, text)
}
