// 导师预算是工作台级账户。规则可跨端携带，实际额度只能在选定的记账服务预留，离线副本不能重新获得一份预算。
package domain

import (
	"encoding/hex"
	"errors"
	"slices"
)

// TutorLimits 保存手动调用开关、日月次数和用量。零表示该项不限，价格为每百万 tokens 的千分之一美元数。
type TutorLimits struct {
	// 只允许绑定当前宿主服务内的公开模型名。空值沿用默认模型，旧预算序列化保持不变。
	LightModel  string `json:"light_model,omitempty"`
	CodeModel   string `json:"code_model,omitempty"`
	ReasonModel string `json:"reason_model,omitempty"`
	LocalOnly   bool   `json:"local_only,omitempty"`
	Mode        string `json:"mode"`
	DayCalls    int64  `json:"day_calls"`
	MonthCalls  int64  `json:"month_calls"`
	DayTokens   int64  `json:"day_tokens"`
	MonthTokens int64  `json:"month_tokens"`
	InputRate   int64  `json:"input_rate"`
	OutputRate  int64  `json:"output_rate"`
}

// BudgetRule 是由当前服务签发的不可变修订。计价对象为公开模型路由摘要，不携带密钥、私有地址、提问或用量。
type BudgetRule struct {
	TutorLimits
	ID         string   `json:"id"`
	Seq        int      `json:"seq"`
	Parents    []string `json:"parents,omitempty"`
	Service    string   `json:"service,omitempty"`
	PriceRoute string   `json:"price_route,omitempty"`
}

// BudgetPolicy 保存尚未被替代的版本。存在冲突或父项未到齐时拒绝外发，用户核对全部版本后再统一修订。
type BudgetPolicy struct {
	Heads      []string     `json:"heads"`
	Choices    []BudgetRule `json:"choices"`
	Incomplete bool         `json:"incomplete"`
	seq        int
}

// Validate 无参数，返回修订结构、额度量级或计价不完整的错误。限制输入范围，保证用量乘单价不会溢出。
func (r BudgetRule) Validate() error {
	if len(r.ID) != 36 || r.Seq < 1 || r.Seq > 1000000 || (r.Seq == 1) != (len(r.Parents) == 0) || !slices.IsSorted(r.Parents) {
		return errors.New("预算修订链不完整")
	}
	for i, id := range r.Parents {
		if len(id) != 36 || id == r.ID || i > 0 && r.Parents[i-1] == id {
			return errors.New("预算父版本无效")
		}
	}
	if r.Mode != "limited" && r.Mode != "off" && r.Mode != "manual" || r.Mode == "limited" && len(r.Service) != 36 || r.Service != "" && len(r.Service) != 36 {
		return errors.New("预算模式或记账服务无效")
	}
	if r.Mode != "limited" {
		if r.TutorLimits != (TutorLimits{Mode: r.Mode}) || r.PriceRoute != "" || r.Mode == "manual" && r.Service != "" {
			return errors.New("关闭限额时不能附加计价参数")
		}
		return nil
	}
	if r.DayCalls < 0 || r.MonthCalls < 0 || r.DayCalls > 1000000 || r.MonthCalls > 1000000 || r.DayTokens < 0 || r.MonthTokens < 0 || r.DayTokens > 1000000000 || r.MonthTokens > 1000000000 || r.DayTokens+r.MonthTokens+r.DayCalls+r.MonthCalls == 0 {
		return errors.New("请设置至少一项额度，次数上限一百万，用量上限十亿")
	}
	if err := r.validateModelNames(); err != nil {
		return err
	}
	_, badRoute := hex.DecodeString(r.PriceRoute)
	if badRoute != nil || r.InputRate < 0 || r.OutputRate < 0 || r.InputRate > 10000000 || r.OutputRate > 10000000 || (r.InputRate == 0) != (r.OutputRate == 0) || r.BindsRoute() && len(r.PriceRoute) != 64 || !r.BindsRoute() && r.PriceRoute != "" {
		return errors.New("请同时填写输入和输出单价，每百万 tokens 最高一万美元，或同时留空")
	}
	return nil
}

// ReplayBudgets 接收乱序预算历史，返回全部当前分支及缺项标记。循环、重复版本或伪造序号均返回错误。
func ReplayBudgets(rows []BudgetRule) (BudgetPolicy, error) {
	p := BudgetPolicy{Heads: []string{}, Choices: []BudgetRule{}}
	seq := map[string]int{}
	used := map[string]bool{}
	for _, r := range rows {
		if err := r.Validate(); err != nil {
			return p, err
		}
		if seq[r.ID] != 0 {
			return p, errors.New("重复预算记录")
		}
		seq[r.ID] = r.Seq
		p.seq = max(p.seq, r.Seq)
		for _, id := range r.Parents {
			used[id] = true
		}
	}
	for _, r := range rows {
		latest := 0
		missing := false
		for _, id := range r.Parents {
			if seq[id] == 0 {
				missing = true
				p.Incomplete = true
			}
			if seq[id] >= r.Seq {
				return p, errors.New("预算修订顺序无效")
			}
			latest = max(latest, seq[id])
		}
		if !missing && r.Seq != latest+1 {
			return p, errors.New("预算父项次序不连续")
		}
		if !used[r.ID] {
			p.Heads = append(p.Heads, r.ID)
			p.Choices = append(p.Choices, r)
		}
	}
	slices.Sort(p.Heads)
	return p, nil
}

// Revise 接收用户所见版本、选择的额度、本机服务标识与本次公开计价路由摘要，返回新修订或权限、冲突错误。
func (p BudgetPolicy) Revise(id string, parents []string, limits TutorLimits, local, route string) (BudgetRule, error) {
	var r BudgetRule
	if p.Incomplete || !slices.Equal(p.Heads, parents) {
		return r, errors.New("预算规则已更新，请刷新核对全部版本")
	}
	if !p.CanEdit(local) {
		return r, errors.New("请连接原记账服务修改预算，其他服务不可自行重领额度")
	}
	r = BudgetRule{ID: id, Parents: parents, Seq: p.seq + 1, TutorLimits: limits}
	// 合并时可能同时存在未绑定分支和已绑定分支。暂停必须保留原记账权，不能让排序决定其他设备是否可接管。
	bound := false
	for _, branch := range p.Choices {
		bound = bound || branch.Service != ""
	}
	if limits.Mode == "limited" || limits.Mode == "off" && bound {
		r.Service = local
	}
	if limits.BindsRoute() {
		r.PriceRoute = route
	}
	return r, r.Validate()
}

// CanEdit 接收本服务身份，返回是否可设置预算。多端首次并发设置产生分歧时，须在其中一个原记账服务明确处理，无错误。
func (p BudgetPolicy) CanEdit(local string) bool {
	if p.Incomplete {
		return false
	}
	bound := false
	for _, r := range p.Choices {
		if r.Service == "" {
			continue
		}
		bound = true
		if r.Service == local {
			return true
		}
	}
	return !bound
}

// Current 接收当前服务编号，返回可用于预览的规则。未配置时保留按次手动授权，禁止在其他实例按本机余额调用。
func (p BudgetPolicy) Current(local string) (BudgetRule, error) {
	if p.Incomplete || len(p.Heads) > 1 {
		return BudgetRule{}, errors.New("预算版本未齐或有冲突，请先同步并核对")
	}
	if len(p.Heads) == 0 {
		return BudgetRule{TutorLimits: TutorLimits{Mode: "manual"}}, nil
	}
	r := p.Choices[0]
	if r.Mode == "off" {
		return r, errors.New("已暂停全部导师调用，请在私人导师的预算中恢复")
	}
	if r.Mode == "limited" && r.Service != local {
		return r, errors.New("此服务没有共享额度，请连接设置预算的工作台服务")
	}
	return r, nil
}

// TutorMeter 表示一个日历周期内已占用的次数、用量及已知单价下的费用估计。缺少回执时保留原预留。
type TutorMeter struct {
	Calls    int64 `json:"calls"`
	Tokens   int64 `json:"tokens"`
	Held     int64 `json:"held"`
	Micros   int64 `json:"micros"`
	Unpriced int64 `json:"unpriced"`
}

// TutorQuote 将预览绑定到确定的规则修订。输入按 UTF-8 字节加消息开销留量，不承诺等于服务商的分词或账单。
type TutorQuote struct {
	Speech   bool   `json:"speech,omitempty"`
	Revision string `json:"revision"`
	Reserved int64  `json:"reserved"`
	Micros   int64  `json:"micros"`
}

// Estimate 接收输入和输出用量、路由标识，返回估算微美元。单价缺失或路由不匹配时返回零表示未计价，无异常。
func (r BudgetRule) Estimate(input, output int64, route string) int64 {
	if route == "" || r.PriceRoute != route || input <= 0 || output <= 0 || input > 100000000 || output > 100000000 {
		return 0
	}
	return (input*r.InputRate + output*r.OutputRate + 999) / 1000
}

// Quote 接收将实际发送的提示和公开模型路由摘要，返回单次预留及费用估计，无外部调用或错误。
func (r BudgetRule) Quote(p TutorPrompt, route string) TutorQuote {
	// 语音按次占用同一账户的调用名额。服务商按音频计价，不能用描述文字的长度虚构用量或套用对话价格。
	if p.Speech {
		return TutorQuote{Speech: true, Revision: r.ID}
	}
	input := int64(len(p.User)+len(p.System)) + 256
	return TutorQuote{Revision: r.ID, Reserved: input + int64(p.Limit), Micros: r.Estimate(input, int64(p.Limit), route)}
}

// Check 接收预览和服务端日、月用量，返回超额或规则变化错误。预览检查仅供提示，发送前须在写事务内重算。
func (r BudgetRule) Check(q TutorQuote, day, month TutorMeter) error {
	if r.ID != q.Revision || q.Speech && (q.Reserved != 0 || q.Micros != 0) || !q.Speech && (q.Reserved <= 0 || q.Reserved > 1000000) {
		return errors.New("预算已更新，请重新预览")
	}
	if r.DayCalls > 0 && day.Calls >= r.DayCalls || r.DayTokens > 0 && day.Tokens+q.Reserved > r.DayTokens {
		return errors.New("今日导师额度不足，未发送")
	}
	if r.MonthCalls > 0 && month.Calls >= r.MonthCalls || r.MonthTokens > 0 && month.Tokens+q.Reserved > r.MonthTokens {
		return errors.New("本月导师额度不足，未发送")
	}
	return nil
}
