// 保持率校准只重放本人已有的有效评分，预测必须发生在对应评分进入模型之前。
// 由用户决定是否将建议带入普通策略预览。样本与统计都是可再生投影，不写入策略修订、同步或备份。
package domain

import (
	"math"
	"slices"
	"time"
)

// retentionSample 是单次评分之前的预测和当次回忆结果。只保留校准所需的数值，不含问题、答案或事件号。
type retentionSample struct {
	at         time.Time
	predicted  float64
	remembered float64
}

// RetentionCalibration 汇集一次请求内各独立单元的样本，目标使用百分数整数，与现有策略输入精度一致。
type RetentionCalibration struct {
	target  int
	samples []retentionSample
	units   int
}

// RetentionAdvice 是页面可见的统计和建议。样本不足时不提供替代值，旧策略继续生效。
type RetentionAdvice struct {
	Target    int     `json:"target"`
	Suggested int     `json:"suggested,omitempty"`
	Samples   int     `json:"samples"`
	Units     int     `json:"units"`
	Verified  int     `json:"verified"`
	Expected  float64 `json:"expected"`
	Observed  float64 `json:"observed"`
	Reason    string  `json:"reason"`
}

// NewRetentionCalibration 接收通过策略校验的目标百分比（int），返回本次计算的独立累加器。无外部调用或错误。
func NewRetentionCalibration(target int) *RetentionCalibration {
	return &RetentionCalibration{target: target}
}

// observedMemory 包装一个单元专属的模型端口，以便复用正式排期的排序、去重、未来时间过滤和评分归一规则。
type observedMemory struct {
	MemoryModel
	previous  time.Time
	collector *RetentionCalibration
}

// Next 接收有效评分 e（ReviewEvent），在查看本次结果前取得回忆预测，返回原模型给出的天数，无外部错误。
func (m *observedMemory) Next(e ReviewEvent) int {
	// 首次接触与短时重复不提供跨日保持证据。偏离目标过远的历史也不能用来推断目标附近的误差。
	if !m.previous.IsZero() && e.At.Sub(m.previous) >= 24*time.Hour {
		p := m.RecallAt(e.At)
		if p >= 0 && p <= 1 && math.Abs(p*100-float64(m.collector.target)) <= 10 {
			sample := retentionSample{at: e.At, predicted: p}
			if e.Grade != "again" {
				sample.remembered = 1
			}
			m.collector.samples = append(m.collector.samples, sample)
		}
	}
	m.previous = e.At
	return m.MemoryModel.Next(e)
}

// Observe 接收单元有效评分列表、截止时刻和独立模型，累积有效样本，无返回值。空列表、无模型或未知时钟不参与。
func (c *RetentionCalibration) Observe(events []ReviewEvent, now time.Time, model MemoryModel) {
	if len(events) < 2 || model == nil || now.IsZero() {
		return
	}
	before := len(c.samples)
	policy := DefaultPolicy(true)
	policy.Retention = float64(c.target) / 100
	ReplayReview(policy, events, now, &observedMemory{MemoryModel: model, collector: c})
	if len(c.samples) > before {
		c.units++
	}
}

// Advice 无参数，按时间留出最近约四分之一的样本，返回历史统计和通过留出检验的候选保持率，无写入和错误。
// 只校准模型在目标附近的平均预测偏差，不修改被冻结的模型权重，不把自评分数解释成未来记忆保证。
func (c *RetentionCalibration) Advice() RetentionAdvice {
	n := len(c.samples)
	result := RetentionAdvice{Target: c.target, Samples: n, Units: c.units}
	for _, s := range c.samples {
		result.Expected += s.predicted
		result.Observed += s.remembered
	}
	if n > 0 {
		result.Expected /= float64(n)
		result.Observed /= float64(n)
	}
	if n < 40 || c.units < 5 {
		result.Reason = "至少需要 5 个单元的 40 次有效回忆。样本不足，建议保持原设置。"
		return result
	}
	// 同秒到达的多条评分全部放在同一侧，防止同一批离线评分同时参与拟合和验证。
	slices.SortStableFunc(c.samples, func(a, b retentionSample) int { return a.at.Compare(b.at) })
	cut := n - n/4
	for cut > 0 && c.samples[cut-1].at.Equal(c.samples[cut].at) {
		cut--
	}
	if cut < 30 {
		result.Reason = "不同时间的样本还不够，暂时无法独立验证。"
		return result
	}
	result.Verified = n - cut
	// 在 ±5 个百分点内寻找最小预测平方误差。补入 20 个无偏差的等效样本，减弱小样本导致的大幅调整。
	// 历史实际回忆低于预测时需提高目标以缩短间隔，因而验证新预测时要从历史预测中减去该偏差。
	best := 0.0
	candidate := c.target
	for value := max(70, c.target-5); value <= min(97, c.target+5); value++ {
		delta := float64(value-c.target) / 100
		change := retentionLossChange(c.samples[:cut], delta) + 20*delta*delta
		if change < best {
			best = change
			candidate = value
		}
	}
	if candidate == c.target || retentionLossChange(c.samples[cut:], float64(candidate-c.target)/100) >= 0 {
		result.Reason = "近期样本没有支持更好的调整，建议保留填写的目标。"
		return result
	}
	result.Suggested = candidate
	result.Reason = "在最近留出的样本中，修正后的回忆预测误差更小。实际复习次数请看负担预览。"
	return result
}

// retentionLossChange 接收一组历史样本和候选变化量（float64），返回修正前后的平方误差差值。概率截断在零至一之间，无异常。
func retentionLossChange(samples []retentionSample, delta float64) float64 {
	change := 0.0
	for _, sample := range samples {
		initial := sample.predicted - sample.remembered
		adjusted := min(1.0, max(0.0, sample.predicted-delta)) - sample.remembered
		change += adjusted*adjusted - initial*initial
	}
	return change
}
