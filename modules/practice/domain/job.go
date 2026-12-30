// 岗位模拟以本人确认的一份复盘为聚合。未交卷的文字、临时材料和授权从不进入该模型。评分为自评，不发放能力证据。
package domain

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// JobTurn 固定某轮实际展示的问题及本人提交的回答。计时为客户端自述，仅帮助复盘，不可用于考试判分。
type JobTurn struct {
	// 仅语音练习没有文字作答。此标记只在提交时使用，存储沿用消息正文的明确说明，不携带录音或另行授予访问权。
	VoiceOnly bool   `json:"voice_only,omitempty"`
	Topic     string `json:"topic"`
	Prompt    string `json:"prompt"`
	Answer    string `json:"answer"`
	Seconds   int    `json:"seconds"`
}

// AnswerText 无参数，返回用于历史复盘的本轮正文。纯口述只留下练习方式，不将缺失的回答内容冒充转写或评分证据，无错误。
func (turn JobTurn) AnswerText() string {
	if turn.VoiceOnly {
		return "本轮仅作语音练习，未保存录音或转写。"
	}
	return turn.Answer
}

// JobCardDraft 是本人在复盘中整理的待确认卡片，每轮最多一张。只接受核对过的正反面，牌组、权限和状态不能从外部指定。
type JobCardDraft struct {
	Turn  int    `json:"turn"`
	Front string `json:"front"`
	Back  string `json:"back"`
}

// JobReview 是本人逐项核对后提交的复盘。独立的简历、招聘描述、经历原文和模型指令均不在接收范围。
type JobReview struct {
	Cards   []JobCardDraft `json:"cards,omitempty"`
	ID      string         `json:"id"`
	Role    string         `json:"role"`
	Level   string         `json:"level"`
	Mode    string         `json:"mode"`
	Style   string         `json:"style"`
	Minutes int            `json:"minutes"`
	Strict  bool           `json:"strict"`
	Seconds int            `json:"seconds"`
	End     string         `json:"end"`
	Turns   []JobTurn      `json:"turns"`
	Ratings map[string]int `json:"ratings"`
	Weak    []string       `json:"weak"`
	Next    string         `json:"next"`
}

// Title 无参数，返回面试历史标题。标题仅由可公开给面试历史的岗位、级别与类型组成，不拼接隐私输入。
func (j JobReview) Title() string { return j.Role + " · " + j.Level + " · " + j.Mode }

// Summary 无参数，返回可复盘的计时、轮次与下一步。严格计时只是本人练习方式，不给出系统认证。
func (j JobReview) Summary() string {
	clock := "建议"
	if j.Strict {
		clock = "严格"
	}
	summary := fmt.Sprintf("%s风格 · %s计时 %d 分钟 · 用时 %d 分 %d 秒\n%s，共记录 %d 轮。评分为本人自评，不计入掌握度。\n下次改进\n%s", j.Style, clock, j.Minutes, j.Seconds/60, j.Seconds%60, j.End, len(j.Turns), j.Next)
	// 只记录当初的制卡轮次。卡片之后可独立修改或删除，不把正反面复制进面试报告或在重试时重新生成。
	if len(j.Cards) > 0 {
		turns := make([]string, 0, len(j.Cards))
		for _, card := range j.Cards {
			turns = append(turns, fmt.Sprint(card.Turn))
		}
		summary += "\n已提交待确认卡片的轮次：" + strings.Join(turns, "、")
	}
	return summary
}

// Validate 无参数，返回当前复盘的首个校验错误。拒绝空作答、伪造的评价维度及不符合计时方式的状态。
func (j JobReview) Validate() error {
	// short 接收单行文字和最大字符数，返回是否适用于标题和标签。禁止换行，防止混入整段材料。
	short := func(s string, n int) bool {
		return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= n && !strings.ContainsAny(s, "\r\n\x00")
	}
	if !studyRecordUUID.MatchString(j.ID) || !short(j.Role, 40) || !slices.Contains([]string{"实习", "初级", "中级", "高级", "负责人"}, j.Level) || !slices.Contains([]string{"快速专项", "技术", "算法", "项目", "系统设计", "行为", "压力", "完整多轮"}, j.Mode) || !slices.Contains([]string{"友好", "标准", "深挖", "压力"}, j.Style) || (j.Mode == "压力") != (j.Style == "压力") {
		return errors.New("请核对岗位、级别、面试类型和风格")
	}
	if j.Minutes < 1 || j.Minutes > 120 || j.Seconds < 0 || j.Seconds > 86400 || !slices.Contains([]string{"正常完成", "主动停止", "计时结束"}, j.End) || j.Strict && j.Seconds > j.Minutes*60 || j.End == "计时结束" && (!j.Strict || j.Seconds != j.Minutes*60) {
		return errors.New("请核对面试时长与结束方式")
	}
	if len(j.Turns) < 1 || len(j.Turns) > 16 || len(j.Ratings) != 3 || len(j.Weak) > 6 || strings.TrimSpace(j.Next) == "" || len(j.Next) > 4096 {
		return errors.New("请至少完成一轮作答，补齐三个自评维度与下次改进计划")
	}
	for _, key := range []string{"表达结构", "技术深度", "证据与权衡"} {
		if j.Ratings[key] < 1 || j.Ratings[key] > 5 {
			return errors.New("自评分值应在 1 至 5 之间")
		}
	}
	for i, tag := range j.Weak {
		if !short(tag, 40) || slices.Contains(j.Weak[:i], tag) {
			return errors.New("薄弱项不允许为空、重复或超过 40 字")
		}
	}
	// 按原始轮次排序可以让同一组草稿的重试总是得到相同的映射。空答案、重复、越界和控制字符在开事务前拒绝。
	last := 0
	for _, card := range j.Cards {
		if card.Turn <= last || card.Turn > len(j.Turns) || strings.TrimSpace(card.Front) == "" || strings.TrimSpace(card.Back) == "" ||
			utf8.RuneCountInString(card.Front) > 2000 || utf8.RuneCountInString(card.Back) > 4000 || strings.ContainsRune(card.Front, 0) || strings.ContainsRune(card.Back, 0) {
			return errors.New("待确认卡片应按已有轮次排列，每轮最多一张，问题和答案分别限 2000 与 4000 字")
		}
		last = card.Turn
	}
	elapsed := 0
	for _, turn := range j.Turns {
		// 纯口述和文字作答互斥，防止把夹带的文字误当作无需保留的录音而静默丢弃。
		invalidAnswer := turn.VoiceOnly && turn.Answer != "" || !turn.VoiceOnly && strings.TrimSpace(turn.Answer) == ""
		if !short(turn.Topic, 50) || strings.TrimSpace(turn.Prompt) == "" || len(turn.Prompt) > 4096 || invalidAnswer || len(turn.Answer) > 16384 || turn.Seconds < 0 || turn.Seconds > j.Seconds-elapsed {
			return errors.New("请检查每轮的问题、回答和用时")
		}
		elapsed += turn.Seconds
	}
	return nil
}
