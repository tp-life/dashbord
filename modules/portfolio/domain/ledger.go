// Package domain 定义资产账本。所有真实事实只在此上下文内核算，任何分支冲突都必须由用户选定版本。
package domain

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Account 为独立核算的叶账户或仅供汇总的父账户，父节点不允许直接记账。
type Account struct {
	ID, Name, Kind, Parent, Icon, Color string
	Archived                            bool
}

// Entry 是原币凭证。金额、数量、价格均为十进制文本，空成本和零成本必须区分。
type Entry struct {
	Pending                                                                                            bool   `json:",omitempty"`
	Industry                                                                                           string `json:",omitempty"`
	Row                                                                                                int    `json:",omitempty"`
	Review                                                                                             string `json:",omitempty"`
	Latest, Mark, Index, Available                                                                     string `json:",omitempty"`
	ID, Account, Kind, Ref, Currency, To, Other, Qty, Price, Amount, Fee, FeeCurrency, FeeRate, Tax    string
	Source, External, Note, Plan, Attachment, Side, Mode, MarginMode, Multiplier, Leverage, Settlement string
	At                                                                                                 time.Time
	Confirmed                                                                                          bool
}

// Batch 是设备提交的不可变原子变更，首父版本决定回放链，其他父版本仅用于保留冲突证据。
type Batch struct {
	ID                          string
	Parents                     []string
	At                          time.Time
	Actor, Reason, Method, File string
	Account                     *Account
	Entries                     []Entry
	Reverse                     []string
	Point                       *Point
}

// Journal 是按批次标识索引的只增版本图，合并远端批次不覆盖本地事实。
type Journal map[string]Batch

// Ledger 是从一条已确认历史重建的有效事实，撤销记录仅影响投影。
type Ledger struct {
	valuationOnly bool
	Pending       []Entry
	Accounts      map[string]Account
	Entries       []Entry
	Method        string
	History       []Batch
	Points        []Point
}

// Heads 无参数，返回按标识排序的未被后续版本引用的分支，空账本无分支，不执行外部操作。
func (j Journal) Heads() []string {
	used := map[string]bool{}
	for _, b := range j {
		for _, p := range b.Parents {
			used[p] = true
		}
	}
	ids := []string{}
	for id := range j {
		if !used[id] {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// CheckGraph 无参数，按父子关系检查全图。缺失版本及循环依赖拒绝恢复，防止孤立分支被当作完整历史。
func (j Journal) CheckGraph() error {
	degree := map[string]int{}
	children := map[string][]string{}
	var ready []string
	for id, b := range j {
		if id == "" || id != b.ID || b.At.IsZero() || b.Actor == "" {
			return errors.New("批次身份不完整")
		}
		degree[id] = len(b.Parents)
		if len(b.Parents) == 0 {
			ready = append(ready, id)
		}
		for _, p := range b.Parents {
			children[p] = append(children[p], id)
		}
	}
	for len(ready) > 0 {
		id := ready[0]
		ready = ready[1:]
		delete(degree, id)
		for _, c := range children[id] {
			degree[c]--
			if degree[c] == 0 {
				ready = append(ready, c)
			}
		}
	}
	if len(degree) > 0 {
		return errors.New("账本版本尚未到齐或存在循环，暂停计算")
	}
	return nil
}

// Project 输入分支头标识，返回已生效凭证及审计轨迹。空标识仅用于空账本，缺少历史或无效业务时失败。
func (j Journal) Project(head string) (Ledger, error) {
	l := Ledger{Accounts: map[string]Account{}, Method: "average"}
	if err := j.CheckGraph(); err != nil {
		return l, err
	}
	if head == "" && len(j) > 0 {
		return l, errors.New("需要指定账本版本")
	}
	for head != "" {
		b, ok := j[head]
		if !ok {
			return l, errors.New("版本不存在")
		}
		l.History = append(l.History, b)
		head = ""
		if len(b.Parents) > 0 {
			head = b.Parents[0]
		}
	}
	slices.Reverse(l.History)
	live := map[string]Entry{}
	seen := map[string]bool{}
	var order []string
	for _, b := range l.History {
		if b.Point != nil {
			pt := *b.Point
			if pt.Base != "CNY" && pt.Base != "USD" || pt.Source == "" || pt.At.IsZero() {
				return l, errors.New("估值需要时间、来源和本币")
			}
			for _, m := range []map[string]string{pt.Prices, pt.Rates} {
				for _, val := range m {
					v, err := Parse(val)
					if err != nil || v.cmp(zero) <= 0 {
						return l, errors.New("价格或汇率无效")
					}
				}
			}
			for ref, raw := range pt.ExitFees {
				if n, err := Parse(raw); err != nil || n.cmp(zero) < 0 || raw == "" || pt.Prices[ref] == "" {
					return l, errors.New("预计卖出费税需为非负金额并提供相应价格")
				}
			}
			for _, old := range l.Points {
				if old.At.Equal(pt.At) && old.Base == pt.Base {
					return l, errors.New("重复估值时刻")
				}
			}
			if v, err := Parse(pt.Index); err != nil || v.cmp(zero) < 0 {
				return l, errors.New("基准值无效")
			}
			l.Points = append(l.Points, pt)
		}
		if b.Method != "" {
			if b.Method != "average" && b.Method != "fifo" {
				return l, errors.New("未知成本法")
			}
			l.Method = b.Method
		}
		if a := b.Account; a != nil {
			if a.ID == "" || strings.TrimSpace(a.Name) == "" || len(a.Name) > 120 || a.Parent == a.ID || !slices.Contains([]string{"group", "stock", "crypto", "fund", "wallet", "cash", "other", "spot", "perp"}, a.Kind) {
				return l, errors.New("请核对账户名称、分类及归属")
			}
			if old, ok := l.Accounts[a.ID]; ok && (old.Kind != a.Kind || old.Parent != a.Parent) {
				return l, errors.New("已建立账户不能改写核算层级")
			}
			if a.Parent != "" && (a.Kind == "group" || l.Accounts[a.Parent].Kind != "group" || l.Accounts[a.Parent].Archived) {
				return l, errors.New("父账户必须为有效的汇总账户")
			}
			l.Accounts[a.ID] = *a
		}
		if len(b.Reverse) > 0 && strings.TrimSpace(b.Reason) == "" {
			return l, errors.New("冲销必须填写原因")
		}
		for _, id := range b.Reverse {
			if _, ok := live[id]; !ok {
				return l, errors.New("冲销目标已失效")
			}
			delete(live, id)
		}
		for _, e := range b.Entries {
			if e.ID == "" || seen[e.ID] || e.At.IsZero() || !currency.MatchString(e.Currency) {
				return l, errors.New("凭证标识、有效时间或币种不合法")
			}
			if !l.writable(e.Account) || (e.Kind == "transfer" && (!l.writable(e.To) || e.To == e.Account)) {
				return l, errors.New("请选择不同的可用末级账户")
			}
			// 待核权益是同一账本内的凭证草案，必须有完整的公司事件身份。普通交易不能通过挂起规避校验。
			if e.Pending && (e.Confirmed || e.Side != "" || !slices.Contains([]string{"dividend", "rights", "split"}, e.Kind) || strings.TrimSpace(e.Ref) == "" || strings.TrimSpace(e.Source) == "" || strings.TrimSpace(e.External) == "") {
				return l, errors.New("待核公司事件需填写标的、来源和事件编号，不能同时确认")
			}
			seen[e.ID] = true
			live[e.ID] = e
			order = append(order, e.ID)
		}
	}
	// 有效时点相同时保留批次链和原文件顺序。用稳定业务编号去重，不合并同秒同价的真实成交。
	external := map[string]bool{}
	for _, id := range order {
		e, ok := live[id]
		if !ok {
			continue
		}
		if k := e.Identity(); k != "" {
			if external[k] {
				return l, fmt.Errorf("重复成交或公司事件 %s", e.External)
			}
			external[k] = true
		}
		// 挂起项参与去重，但从全部现金、持仓、收益和对账投影隔离。确认时在同一批次冲销原项并登记到账凭证。
		if e.Pending {
			l.Pending = append(l.Pending, e)
			continue
		}
		l.Entries = append(l.Entries, e)
	}
	slices.SortStableFunc(l.Pending, compareTime)
	slices.SortStableFunc(l.Entries, compareTime)
	return l, nil
}

// compareTime 输入两个凭证，返回成交时点的先后关系，相同时由稳定排序保持原序，无错误。
func compareTime(a, b Entry) int { return a.At.Compare(b.At) }

// Identity 无参数，返回账户和来源限定的外部业务编号。无编号返回空串，交由文件行号识别。
func (e Entry) Identity() string {
	if e.External == "" {
		return ""
	}
	scope := e.Account + "\x00" + e.Source + "\x00" + e.External
	if slices.Contains([]string{"split", "rights", "dividend"}, e.Kind) {
		scope += "\x00" + e.Ref + "\x00" + e.At.Format(time.DateOnly)
	}
	return scope
}

// writable 输入账户标识，返回账户及其父级是否允许新增业务，未知账户一律拒绝。
func (l Ledger) writable(id string) bool {
	a, ok := l.Accounts[id]
	return ok && a.Kind != "group" && !a.Archived && !l.Accounts[a.Parent].Archived
}

// currency 仅接受稳定的币种代号，不将稳定币替换成美元。
var currency = regexp.MustCompile("^[A-Z][A-Z0-9]{1,11}$")
