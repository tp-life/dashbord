// 语境生词本以一次取词为聚合根。相同拼写在不同文章里可以有不同含义，不能仅按拼写合并。
// 听写与迁移练习都是独立事实，保留用户自评和辅助情况，不向通用掌握度推送推测性分数。
package domain

import (
	"errors"
	"regexp"
	"strings"
)

// LanguageEntry 保存一个生词或一次作答。根记录只保留确认的原句和出处说明，子记录以稳定编号关联。
// 不接收音频、照片、转写授权或自动判分，听写对照始终可由原句和作答重算。
type LanguageEntry struct {
	ID        string `json:"id"`
	Root      string `json:"root"`
	Kind      string `json:"kind"`
	At        int64  `json:"at"`
	Word      string `json:"word,omitempty"`
	Sentence  string `json:"sentence,omitempty"`
	Source    string `json:"source,omitempty"`
	Meaning   string `json:"meaning,omitempty"`
	Structure string `json:"structure,omitempty"`
	Answer    string `json:"answer,omitempty"`
	Review    string `json:"review,omitempty"`
	Assisted  bool   `json:"assisted,omitempty"`
	Scene     string `json:"scene,omitempty"`
}

var englishWord = regexp.MustCompile("[A-Za-z]+(?:['’-][A-Za-z]+)*")

// Validate 无参数，返回字段或归属错误。仅允许明确的训练类型，防止作答夹带另一份出处或用空答制造成绩。
func (e LanguageEntry) Validate() error {
	if !studyRecordUUID.MatchString(e.ID) || !studyRecordUUID.MatchString(e.Root) || e.At <= 0 {
		return errors.New("生词或练习编号无效")
	}
	for _, limit := range []struct {
		value string
		max   int
	}{{e.Word, 80}, {e.Sentence, 2048}, {e.Source, 512}, {e.Meaning, 1024}, {e.Structure, 1024}, {e.Answer, 4096}, {e.Review, 2048}, {e.Scene, 40}} {
		if len([]rune(limit.value)) > limit.max || strings.TrimSpace(limit.value) != limit.value || strings.ContainsRune(limit.value, 0) {
			return errors.New("请核对生词或作答的长度与首尾空白")
		}
	}
	if e.Kind == "word" {
		if e.ID != e.Root || e.Word == "" || englishWord.FindString(e.Word) != e.Word || !containsWord(e.Sentence, e.Word) || e.Source == "" || e.Meaning == "" || e.Answer != "" || e.Assisted || e.Review != "" || e.Scene != "" {
			return errors.New("请选择原句中的一个英文单词，填写释义与出处")
		}
		return nil
	}
	if e.ID == e.Root || e.Word != "" || e.Sentence != "" || e.Source != "" || e.Meaning != "" || e.Structure != "" {
		return errors.New("练习不能修改原词条")
	}
	if e.Kind == "archive" && e.Answer == "" && e.Review == "" && !e.Assisted && e.Scene == "" {
		return nil
	}
	if e.Answer == "" {
		return errors.New("请先完成作答或填写跟读自评")
	}
	switch e.Kind {
	case "dictation", "shadow", "writing":
		if e.Scene != "" {
			return errors.New("当前训练不需要对话场景")
		}
	case "dialogue":
		switch e.Scene {
		case "技术面试", "团队会议", "旅行", "日常交流":
		default:
			return errors.New("请重新选择对话场景")
		}
	default:
		return errors.New("未知的语言训练类型")
	}
	return nil
}

// containsWord 接收英文句子与目标词，按完整词对照，返回是否命中。短词不能命中较长单词内部的子串。
func containsWord(sentence, word string) bool {
	for _, token := range englishWord.FindAllString(sentence, -1) {
		if strings.EqualFold(token, word) {
			return true
		}
	}
	return false
}

// CheckOrigin 接收原始生词，返回关联错误。迁移表达必须包含目标词且不能只改标点、大小写或空格。
// 通过检查仅表示形式满足要求，语义是否准确仍由学习者核实。
func (e LanguageEntry) CheckOrigin(origin LanguageEntry) error {
	if origin.Kind != "word" || origin.ID != e.Root {
		return errors.New("未找到对应语境，请等待生词同步")
	}
	if e.Kind == "writing" {
		original := strings.Join(englishWord.FindAllString(origin.Sentence, -1), " ")
		answer := strings.Join(englishWord.FindAllString(e.Answer, -1), " ")
		if !containsWord(e.Answer, origin.Word) || !strings.Contains(answer, " ") || strings.EqualFold(original, answer) {
			return errors.New("请用原词另造一个句子，不能照抄原句")
		}
	}
	return nil
}

// CheckLanguage 接收本词条的全部不可变记录 rows，返回来源缺失、归档或练习类型不符的错误。
// 生词分析只核对原词条，纠错只能绑定该词条下明确选中的写作或对话。并发归档优先于练习，不依赖设备时钟。
func (s TutorSource) CheckLanguage(rows []LanguageEntry) error {
	if s.Kind != "english" || len(s.Heads) != 1 || !studyRecordUUID.MatchString(s.ID) {
		return errors.New("请重新选择英语词条或作答")
	}
	var origin, chosen LanguageEntry
	for _, r := range rows {
		if r.Root != s.ID {
			continue
		}
		if r.Kind == "archive" {
			return errors.New("词条已归档，请重新取词后再分析")
		}
		if r.Kind == "word" && r.ID == s.ID {
			origin = r
		}
		if r.ID == s.Heads[0] {
			chosen = r
		}
	}
	if origin.ID == "" || chosen.ID == "" || chosen.ID != origin.ID && (chosen.Kind != "writing" && chosen.Kind != "dialogue" || chosen.CheckOrigin(origin) != nil) {
		return errors.New("英语词条或所选作答不可用，请核对后重新选择")
	}
	return nil
}
