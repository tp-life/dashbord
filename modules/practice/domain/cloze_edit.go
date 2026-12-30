// 填空的复习身份是卡片号和挖空编号。修改上下文、提示和显示顺序可以保留排期，修改答案组不能复用旧身份。
// 判断时不依赖本端是否已收到评分，避免另一设备尚未补交的成绩在同步后落到不同答案上。
package domain

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
)

// ClozeBinding 描述草案中的一个编号及其可确认的旧编号。一个编号可以包含多个同时隐藏的词。
type ClozeBinding struct {
	Number   int      `json:"number"`
	Previous int      `json:"previous,omitempty"`
	Answers  []string `json:"answers"`
}

// ClozeEdit 是对一次改动的只读解释。只有全部答案组一一对应时，才允许按旧编号生成保留排期的卡面。
type ClozeEdit struct {
	Before    []ClozeBinding `json:"before"`
	After     []ClozeBinding `json:"after"`
	Preserved string         `json:"preserved,omitempty"`
	Reason    string         `json:"reason,omitempty"`
}

// parseBlanks 接收卡面字符串，返回按编号排序的答案组。与卡片交换共用格式，残缺、空答案、嵌套和超过上限时拒绝猜测。
func parseBlanks(front string) ([]ClozeBinding, error) {
	tokens := cardBlank.FindAllString(front, 129)
	if len(tokens) == 0 || len(tokens) > 128 || strings.Contains(cardBlank.ReplaceAllString(front, ""), "{{c") {
		return nil, errors.New("请使用 1 至 128 处完整的 {{c1::答案}} 或 {{c1::答案::提示}}，编号为 1 至 99999")
	}
	groups := map[int][]string{}
	var numbers []int
	for _, token := range tokens {
		number, answer := blankParts(token)
		if answer == "" {
			return nil, errors.New("填空答案不能为空")
		}
		if _, ok := groups[number]; !ok {
			numbers = append(numbers, number)
		}
		groups[number] = append(groups[number], answer)
	}
	slices.Sort(numbers)
	result := make([]ClozeBinding, 0, len(numbers))
	for _, number := range numbers {
		// 同号的多个答案构成一个评分单元。保留重复次数，允许组内位置交换，不做大小写或相似词推断。
		slices.Sort(groups[number])
		result = append(result, ClozeBinding{Number: number, Answers: groups[number]})
	}
	return result, nil
}

// blankParts 接收已经通过 cardBlank 正则的单个标记，返回正整数编号和去除两侧空白的答案，提示不参与身份。合法标记无需额外错误处理。
func blankParts(token string) (int, string) {
	id, rest, _ := strings.Cut(token[3:len(token)-2], "::")
	number, _ := strconv.Atoi(id)
	answer, _, _ := strings.Cut(rest, "::")
	return number, strings.TrimSpace(answer)
}

// signature 无参数，返回排序后答案组的无歧义字符串键。仅用于内存比较，不传给外部服务，字符串列表序列化不会失败。
func (b ClozeBinding) signature() string {
	raw, _ := json.Marshal(b.Answers)
	return string(raw)
}

// PlanClozeEdit 接收旧卡型和正面、新卡型和正面四个字符串，返回编号对照和可选保留方案。新填空不合法时报错。
// 旧卡不能解析时仍允许另存，绝不为了修复旧格式擅自重新分配已有评分。
func PlanClozeEdit(oldKind, oldFront, newKind, newFront string) (ClozeEdit, error) {
	var plan ClozeEdit
	var err error
	newFront = strings.TrimSpace(newFront)
	// 对于旧版保存的残缺格式，用户仅改背面或标签时不应被迫先重写卡面。
	if oldKind == "cloze" && newKind == oldKind && newFront == strings.TrimSpace(oldFront) {
		plan.Preserved = newFront
		return plan, nil
	}
	if newKind == "cloze" {
		plan.After, err = parseBlanks(newFront)
		if err != nil {
			return plan, err
		}
	}
	if oldKind == "cloze" {
		plan.Before, err = parseBlanks(oldFront)
		if err != nil {
			plan.Reason = "旧卡的挖空无法可靠识别，原评分留在旧卡。"
			return plan, nil
		}
	}
	if oldKind != "cloze" || newKind != "cloze" {
		plan.Reason = "切换填空卡型后复习单元发生变化，请另存为新卡。"
		return plan, nil
	}
	oldByNumber := map[int]string{}
	for _, group := range plan.Before {
		oldByNumber[group.Number] = group.signature()
	}
	bound := map[int]int{}
	used := map[int]bool{}
	// 先固定编号和整组答案均相同的挖空。只有剩余旧组中恰好存在一个候选时才能安全恢复编号。
	for i, group := range plan.After {
		if oldByNumber[group.Number] == group.signature() {
			plan.After[i].Previous = group.Number
			bound[group.Number] = group.Number
			used[group.Number] = true
		}
	}
	candidates := map[string][]int{}
	for number, key := range oldByNumber {
		if !used[number] {
			candidates[key] = append(candidates[key], number)
		}
	}
	// 新版也可能把同一个答案拆成多个编号。两边都唯一才显示编号对应，避免把第一个候选误标为已匹配。
	occurrences := map[string]int{}
	for _, group := range plan.After {
		if group.Previous == 0 {
			occurrences[group.signature()]++
		}
	}
	for i, group := range plan.After {
		if group.Previous != 0 {
			continue
		}
		key := group.signature()
		options := candidates[key]
		if len(options) != 1 || occurrences[key] != 1 {
			continue
		}
		plan.After[i].Previous = options[0]
		bound[group.Number] = options[0]
		delete(candidates, key)
	}
	if len(bound) != len(plan.Before) || len(bound) != len(plan.After) {
		plan.Reason = "挖空有新增、移除、答案变化或多个可能的旧编号，不能把旧排期转给新答案。"
		return plan, nil
	}
	// 一次扫描替换所有编号，交换 c1、c2 时不能让前一次替换被后一次再次命中。
	// 回调接收完整标记字符串，返回仅编号变化的同一标记，不修改答案和提示，无错误。
	plan.Preserved = cardBlank.ReplaceAllStringFunc(newFront, func(token string) string {
		number, _ := blankParts(token)
		return "{{c" + strconv.Itoa(bound[number]) + token[strings.Index(token, "::"):]
	})
	return plan, nil
}

// CheckClozeIdentity 接收原卡与拟写卡的卡型、正面字符串，返回能否原位保存的错误。普通卡或未动原文的旧格式继续允许更新标签与状态。
func CheckClozeIdentity(oldKind, oldFront, newKind, newFront string) error {
	if oldKind != "cloze" && newKind != "cloze" || oldKind == newKind && oldFront == newFront {
		return nil
	}
	plan, err := PlanClozeEdit(oldKind, oldFront, newKind, newFront)
	if err != nil {
		return err
	}
	if plan.Preserved == "" || plan.Preserved != newFront {
		return errors.New("挖空和原编号不再对应，请先在知识卡片中核对编号或另存新卡")
	}
	return nil
}
