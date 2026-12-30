// 选段授权的边界测试只使用固定电平的临时采样，不读取文件、用户配置或调用网络。
package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"dashbord/modules/practice/domain"
)

// speechStub 模拟一次语音请求，计数以发现错误外发或未经许可的重试。
type speechStub struct{ calls int }

// Destination 无参数，返回本地测试路由与空错误，预览不计为调用。
func (*speechStub) Destination() (TutorRoute, error) { return TutorRoute{Provider: "asr"}, nil }

// Transcribe 接收测试上下文、路由、语种和采样，返回相对时间与空错误。只检查调用次数，采样不落盘。
func (m *speechStub) Transcribe(_ context.Context, _ TutorRoute, _ string, _ []byte) ([]domain.SpeechCue, error) {
	m.calls++
	return []domain.SpeechCue{{StartMS: 20, EndMS: 450, Text: "确认的片段"}}, nil
}

// TestSpeechSelection 接收测试上下文，无返回。拒绝摘要被改、长度偏差、附加上下文、过长选区和越界结果，失败时直接报告。
func TestSpeechSelection(t *testing.T) {
	samples := make([]byte, 32000)
	sum := sha256.Sum256(samples)
	id := "c9294020-9d4e-4ff1-9033-2db75c026861"
	in := domain.TutorInput{Purpose: "speech", Speech: &domain.SpeechSelection{Digest: hex.EncodeToString(sum[:]), Language: "zh"},
		Source: &domain.TutorSource{ID: id, Heads: []string{id}, Kind: "reading", Reading: &domain.ReadingLines{Clip: domain.MediaClip{
			Version: strings.Repeat("b", 64), StartMS: 61000, EndMS: 62000,
		}}}}
	m := new(speechStub)
	p, err := domain.BuildTutorPrompt(in, nil)
	if err != nil || !p.Speech {
		t.Fatal(err)
	}
	if _, err = BindSpeech(m, in, samples, false); err == nil {
		t.Fatal("预览夹带音频")
	}
	if _, err = BindSpeech(m, in, samples[1:], true); err == nil {
		t.Fatal("采样数不符")
	}
	samples[1] = 1
	if _, err = BindSpeech(m, in, samples, true); err == nil {
		t.Fatal("不同音频复用了授权")
	}
	samples[1] = 0
	client, err := BindSpeech(m, in, samples, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.Generate(t.Context(), TutorRoute{}, domain.TutorPrompt{}); err == nil || m.calls != 0 {
		t.Fatal("允许跨用途调用")
	}
	resp, err := client.Generate(t.Context(), TutorRoute{}, p)
	if err != nil || m.calls != 1 {
		t.Fatal("错误的调用次数", err)
	}
	got, err := in.Transcript(resp.Segments)
	if err != nil || len(got) != 1 || got[0].StartMS != 61020 || got[0].EndMS != 61450 {
		t.Fatal("原件定位错误", err)
	}
	for _, bad := range []domain.SpeechCue{{EndMS: 1001, Text: "越界"}, {StartMS: -1, EndMS: 1, Text: "负数"}, {Text: "缺少时长"}, {EndMS: 1, Text: "空行\n \n第二句"}} {
		if _, err = in.Transcript([]domain.SpeechCue{bad}); err == nil {
			t.Fatal("非法分段未拒绝")
		}
	}
	rule := domain.BudgetRule{TutorLimits: domain.TutorLimits{DayCalls: 1, DayTokens: 50}}
	quote := rule.Quote(p, "")
	if !quote.Speech || quote.Reserved != 0 || quote.Micros != 0 || rule.Check(quote, domain.TutorMeter{}, domain.TutorMeter{}) != nil ||
		rule.Check(quote, domain.TutorMeter{Calls: 1}, domain.TutorMeter{}) == nil {
		t.Fatal("转写应占调用次数且不能套用文本单价")
	}
	in.Text = "另一条消息"
	if _, err = BindSpeech(m, in, nil, false); err == nil {
		t.Fatal("对话上下文混入转写")
	}
	in.Text = ""
	in.Source.Reading.Clip.EndMS = 181001
	if _, err = BindSpeech(m, in, nil, false); err == nil {
		t.Fatal("预览超过两分钟")
	}
}

// TestInterviewSpeechScope 接收测试上下文，无返回。检查独立场次只绑定本轮的语音摘要，不能借课程、跟进提问或私密材料改变用途。
func TestInterviewSpeechScope(t *testing.T) {
	id := "c9294020-9d4e-4ff1-9033-2db75c026861"
	samples := make([]byte, 8000)
	sum := sha256.Sum256(samples)
	job := &domain.InterviewRecording{Session: id, Turn: 16, DurationMS: 250}
	selection := &domain.SpeechSelection{Digest: hex.EncodeToString(sum[:]), Job: job}
	in := domain.TutorInput{Purpose: "job_speech", Speech: selection}
	p, err := domain.BuildTutorPrompt(in, nil)
	if err != nil || !p.Speech || !strings.Contains(p.User, "第 16 轮") || strings.Contains(p.User, id) || strings.Contains(p.User, selection.Digest) {
		t.Fatal("转写授权泄露信息或缺少轮次", err)
	}
	m := new(speechStub)
	if _, err = BindSpeech(m, in, samples, true); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []domain.TutorInput{
		{Purpose: "speech", Speech: selection},
		{Purpose: "job_speech", Speech: selection, Text: "不允许的附加材料"},
		{Purpose: "job_speech", Speech: selection, Previous: id, Quote: "之前的回答"},
		{Purpose: "job_speech", Speech: selection, Source: &domain.TutorSource{Kind: "reading", ID: id}},
		{Purpose: "job_speech", Speech: selection, Captions: &domain.CaptionSelection{}},
		{Purpose: "job_speech"},
	} {
		if _, err = domain.BuildTutorPrompt(bad, nil); err == nil {
			t.Fatal("错误放行其他用途")
		}
	}
	job.Turn = 17
	if _, err = BindSpeech(m, in, nil, false); err == nil {
		t.Fatal("轮次越界")
	}
	job.Turn = 1
	job.DurationMS++
	if _, err = BindSpeech(m, in, samples, true); err == nil {
		t.Fatal("面试授权时长和采样不符")
	}
	job.Session = "另一场"
	if _, err = BindSpeech(m, in, nil, false); err == nil {
		t.Fatal("非法场次")
	}
}

// TestEnglishSpeechScope 接收测试上下文，无返回值。校验本轮语音授权与语言、时长、摘要绑定，禁止借面试许可或附送原文。
func TestEnglishSpeechScope(t *testing.T) {
	samples := make([]byte, 8000)
	sum := sha256.Sum256(samples)
	oral := &domain.InterviewRecording{Session: "c9294020-9d4e-4ff1-9033-2db75c026861", Turn: 1, DurationMS: 250}
	sel := &domain.SpeechSelection{Language: "en", Digest: hex.EncodeToString(sum[:]), Oral: oral}
	in := domain.TutorInput{Purpose: "english_speech", Speech: sel}
	prompt, err := domain.BuildTutorPrompt(in, nil)
	if err != nil || !strings.Contains(prompt.User, "英语") || strings.Contains(prompt.User, oral.Session) {
		t.Fatal(prompt, err)
	}
	if _, err = BindSpeech(new(speechStub), in, samples, true); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []domain.TutorInput{
		{Purpose: "job_speech", Speech: sel},
		{Purpose: "english_speech", Speech: sel, Text: "原句"},
		{Purpose: "english_speech", Speech: &domain.SpeechSelection{Language: "en", Digest: sel.Digest, Oral: oral, Job: oral}},
		{Purpose: "english_speech", Speech: &domain.SpeechSelection{Language: "zh", Digest: sel.Digest, Oral: oral}},
	} {
		if _, err = domain.BuildTutorPrompt(bad, nil); err == nil {
			t.Fatal("未拒绝混用授权")
		}
	}
}
