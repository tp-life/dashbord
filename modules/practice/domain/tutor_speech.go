// 音频选段的按次转写。领域只处理摘要、时间与经核对的字幕结构，音频字节不进入资料、长期记忆、授权记录或同步。
package domain

import (
	"errors"
	"fmt"
	"strings"
)

// SpeechSelection 表示用户试听后准备提交的一段单声道音频。摘要覆盖小端十六位采样，语言留空代表服务端检测。
type SpeechSelection struct {
	Oral     *InterviewRecording `json:"oral,omitempty"`
	Job      *InterviewRecording `json:"job,omitempty"`
	Digest   string              `json:"digest"`
	Language string              `json:"language"`
}

// SpeechCue 的时间相对于授权音频起点，不能指定原视频的其他位置。转换为原件时间时只加用户核对过的开始毫秒。
type SpeechCue struct {
	StartMS int64  `json:"start_ms"`
	EndMS   int64  `json:"end_ms"`
	Text    string `json:"text"`
}

// InterviewRecording 绑定面试或口语练习本轮的临时语音，不含面试题目、简历或回答。每次重录都必须重新核对采样摘要。
type InterviewRecording struct {
	Session    string `json:"session"`
	Turn       int    `json:"turn"`
	DurationMS int64  `json:"duration_ms"`
}

// SpeechRange 无参数，返回原件起点和采样时长（毫秒），用途不符或混入其他材料时返回错误。
// 面试在最终保存前没有持久化场次，只把本地轮次和标识绑定到授权。它不授予访问既有历史或课程的权限。
func (in TutorInput) SpeechRange() (int64, int64, error) {
	src, s := in.Source, in.Speech
	if s == nil || !mediaVersion(s.Digest) || in.Text != "" || in.Focus != nil || in.Variants != nil || in.Captions != nil ||
		in.Mode != "" || in.Goal != "" || in.Version != "" || in.Previous != "" || in.Quote != "" || in.Access != "" || len(in.Memories) > 0 {
		return 0, 0, errors.New("转写只能使用本次试听的音频")
	}
	var start, duration int64
	switch in.Purpose {
	case "english_speech":
		// 口语只绑定临时练习号。禁用其他语音来源，避免把生词和原句附送到识别服务。
		if o := s.Oral; src != nil || s.Job != nil || o == nil || !studyRecordUUID.MatchString(o.Session) || o.Turn != 1 || s.Language != "en" {
			return 0, 0, errors.New("请重新核对本次英语录音")
		}
		duration = s.Oral.DurationMS
	case "job_speech":
		if j := s.Job; s.Oral != nil || src != nil || j == nil || !studyRecordUUID.MatchString(j.Session) || j.Turn < 1 || j.Turn > 16 {
			return 0, 0, errors.New("请在原面试轮次重新录音")
		}
		duration = s.Job.DurationMS
	case "speech":
		if s.Oral != nil || s.Job != nil || src == nil || !src.validReading() || src.Reading.Clip == (MediaClip{}) || src.Reading.Clip.Track != "" ||
			src.WeakPoint != 0 || src.SelfTopic || src.GoalNode != "" {
			return 0, 0, errors.New("转写只能使用本次选中的课程音频")
		}
		start = src.Reading.Clip.StartMS
		duration = src.Reading.Clip.EndMS - start
	default:
		return 0, 0, errors.New("请核对语音用途")
	}
	if duration < 250 || duration > 120000 {
		return 0, 0, errors.New("请重新选择 0.25 至 120 秒的有效音频并试听")
	}
	switch s.Language {
	case "", "zh", "en", "ja", "ko", "fr", "de", "es", "pt", "ru":
	default:
		return 0, 0, errors.New("不支持所选的语音语言")
	}
	return start, duration, nil
}

// speechPrompt 无参数，返回仅供本人核对的预览或范围错误。语音服务只收到音频、语言和识别参数。
func (in TutorInput) speechPrompt() (TutorPrompt, error) {
	_, duration, err := in.SpeechRange()
	if err != nil {
		return TutorPrompt{}, err
	}
	label := "本次选取的"
	if in.Speech.Oral != nil {
		label = "本次英语练习的"
	} else if in.Speech.Job != nil {
		label = fmt.Sprintf("面试第 %d 轮的", in.Speech.Job.Turn)
	}
	return TutorPrompt{Speech: true, User: fmt.Sprintf("只发送%s %d 毫秒单声道音频（16 kHz、16 位 WAV）和语音识别参数。", label, duration)}, nil
}

// Transcript 接收服务端返回的相对时间和转写结果，返回对齐原件的临时字幕或校验错误。
// 服务商只返回正文时由适配器明确标注整段范围。时间溢出、顺序异常或部分结果为空都退回人工核对，不默默丢失原句。
func (in TutorInput) Transcript(rows []SpeechCue) ([]SpeechCue, error) {
	start, duration, err := in.SpeechRange()
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 || len(rows) > 500 {
		return nil, errors.New("未识别到可用的语音段，请缩短区间并核对语言")
	}
	result := make([]SpeechCue, 0, len(rows))
	var last int64
	for _, c := range rows {
		c.Text = strings.TrimSpace(strings.ReplaceAll(c.Text, "\r\n", "\n"))
		if c.StartMS < last || c.StartMS >= c.EndMS || c.EndMS > duration || !captionText(c.Text) {
			return nil, errors.New("转写时间或正文异常，未采用结果，请先核对费用")
		}
		last = c.StartMS
		c.StartMS += start
		c.EndMS += start
		result = append(result, c)
	}
	return result, nil
}
