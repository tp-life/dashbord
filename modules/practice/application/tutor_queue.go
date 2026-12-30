// 后台队列只接管本轮已经核对过的手填问题。输入、结果和许可与授权一起到期，数据库只保存设备执行进度。
package application

import (
	"context"
	"dashbord/modules/practice/domain"
	"errors"
	"time"
)

// QueueTutor 接收学习仓储、模型、身份、操作号及导师输入，返回预估微美元、许可截止秒或校验错误。
// 转交与前台占位共用一把锁。禁止把私有原件、记忆或前一轮引用的单次授权延长到后台。
func (g *TutorGate) QueueTutor(repo TutorRepository, model TutorModel, owner, id string, in domain.TutorInput) (int64, int64, error) {
	denied := errors.New("仅支持已配置共享预算和单价、逐次确认的手填辅导")
	if model == nil || in.Report != nil || in.Job != nil || in.Passage != nil || in.Focus != nil || in.Source != nil || in.Speech != nil || in.Captions != nil || in.Variants != nil || in.Previous != "" || in.Quote != "" || in.Goal != "" || len(in.Memories) > 0 || in.Access != "" {
		return 0, 0, denied
	}
	switch in.Purpose {
	case "coach", "route", "diagnose", "exercise":
	default:
		return 0, 0, denied
	}
	_, digest, _, err := tutorMaterial(repo, owner, in)
	if err != nil {
		return 0, 0, err
	}
	route, err := tutorDestination(repo, model, in)
	if err != nil {
		return 0, 0, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	v := g.grants[id]
	if v == nil || v.owner != owner || v.route != route || v.digest != digest || v.quote.Micros <= 0 || v.cancel != nil || v.result != nil || v.queued != nil || !time.Now().Before(v.expires) {
		return 0, 0, denied
	}
	v.queued = &in
	return v.quote.Micros, v.expires.Unix(), nil
}

// HasQueued 接收 owner 和 id（string），返回该身份是否仍有未过期的排队许可，不触发外部读取或错误。
func (g *TutorGate) HasQueued(owner, id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	v := g.grants[id]
	return v != nil && v.owner == owner && v.queued != nil && time.Now().Before(v.expires)
}

// RunQueued 接收宿主上下文、仓储、模型、身份、操作编号和编号工厂。返回执行错误，模型回执仅保留到授权截止。
// 每次领取只尝试一次，超时、模型变化或部分回执均不会进入自动重试。
func (g *TutorGate) RunQueued(ctx context.Context, repo TutorRepository, model TutorModel, owner, id string, next func() string) error {
	g.mu.Lock()
	v := g.grants[id]
	if v == nil || v.owner != owner || v.queued == nil {
		g.mu.Unlock()
		return errors.New("后台许可已撤销")
	}
	in := *v.queued
	g.mu.Unlock()
	_, err := g.execute(ctx, repo, model, owner, id, in, next, true)
	return err
}

// QueuedResult 接收仓储、模型、身份与操作号，返回只读结果或失效错误。读取不调用生成接口，也不会补发丢失的请求。
func (g *TutorGate) QueuedResult(repo TutorRepository, model TutorModel, owner, id string) (TutorOutput, error) {
	denied := errors.New("结果已失效，请核对本机调用记录")
	g.mu.Lock()
	v := g.grants[id]
	if v == nil || v.owner != owner || v.queued == nil || v.result == nil || model == nil {
		g.mu.Unlock()
		return TutorOutput{}, denied
	}
	in := *v.queued
	g.mu.Unlock()
	_, digest, _, err := tutorMaterial(repo, owner, in)
	route, e := tutorDestination(repo, model, in)
	g.mu.Lock()
	defer g.mu.Unlock()
	if err != nil || e != nil || g.grants[id] != v || route != v.route || digest != v.digest || !time.Now().Before(v.expires) {
		return TutorOutput{}, denied
	}
	return *v.result, nil
}
