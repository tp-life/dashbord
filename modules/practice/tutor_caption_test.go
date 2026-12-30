// 字幕翻译通过真实学习库与本机替身核对授权范围。测试不读媒体、不调用外网，不依赖外部模块的测试接口。
package practice

import (
	"strings"
	"testing"
	"time"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
)

// TestCaptionTranslationGate 接收测试上下文，无返回值。检查跨用途、夹带、错位与版本竞争，任一未授权调用或错误放行立即失败。
func TestCaptionTranslationGate(t *testing.T) {
	_, s := openTestPracticeStore(t)
	id := uuid.NewString()
	version := strings.Repeat("a", 64)
	cmd := domain.MaterialCommand{ID: id, Material: id, Value: domain.MaterialValue{Title: "私有标题", Source: domain.MaterialSource{Format: "video", EndMS: 70000},
		Progress: domain.MaterialProgress{State: "reading", Point: domain.PlaybackPoint{Version: version, AtMS: 61000, Note: "私人笔记"}}}}
	// write 无参数，以一次独立的本地事务写当前命令，返回空。串行模拟另一端修改，写锁不跨越模型调用。
	write := func() {
		t.Helper()
		_, err := localWrite(s, func(u *Store) (domain.MaterialRevision, error) {
			return application.ChangeMaterial(u, cmd, time.Now().Unix())
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	write()
	in := domain.TutorInput{Purpose: "caption_translation", Source: &domain.TutorSource{Kind: "reading", ID: id, Heads: []string{id}, Reading: &domain.ReadingLines{
		Clip: domain.MediaClip{Version: version, StartMS: 60000, EndMS: 63000}}},
		Captions: &domain.CaptionSelection{Language: "en", Track: strings.Repeat("b", 64), Cues: []domain.CaptionSegment{
			{Number: 61, StartMS: 60000, EndMS: 61000, Text: "选择的内容"},
			{Number: 63, StartMS: 62000, EndMS: 63000, Text: "另一段"},
		}}}
	model := &tutorDouble{}
	var gate application.TutorGate
	defer gate.Close()
	// preview 无参数，返回授权号。提示必须恰好包含本人选择的两段与临时序号，不泄露版本、标题、笔记和原段号。
	preview := func() string {
		t.Helper()
		p, err := gate.Preview(s, model, "account", uuid.NewString(), in)
		if err != nil || p.Prompt.User != `[{"index":1,"text":"选择的内容"},{"index":2,"text":"另一段"}]` || !strings.Contains(p.Prompt.System, "英语") {
			t.Fatal("字幕外发范围异常", err, p.Prompt)
		}
		return p.ID
	}
	key := preview()
	in.Captions.Language = "ja"
	if _, err := gate.Run(t.Context(), s, model, "account", key, in, uuid.NewString); err == nil {
		t.Fatal("切换语言复用了授权")
	}
	in.Captions.Language = "en"
	key = preview()
	in.Captions.Track = strings.Repeat("e", 64)
	if _, err := gate.Run(t.Context(), s, model, "account", key, in, uuid.NewString); err == nil {
		t.Fatal("切换字幕复用了授权")
	}
	for _, bad := range []domain.TutorInput{
		{Purpose: "coach", Mode: "quick", Text: "其他目的", Captions: in.Captions},
		{Purpose: in.Purpose, Source: in.Source, Captions: in.Captions, Text: "额外文字"},
		{Purpose: in.Purpose, Source: in.Source, Captions: in.Captions, Memories: []domain.MemoryRef{{ID: uuid.NewString()}}},
	} {
		if _, err := domain.BuildTutorPrompt(bad, nil); err == nil {
			t.Fatal("接受了额外的上下文")
		}
	}
	in.Captions.Cues[1].EndMS++
	if _, err := domain.BuildTutorPrompt(in, nil); err == nil {
		t.Fatal("越界字幕未拒绝")
	}
	in.Captions.Cues[1].EndMS--
	lines := []domain.CaptionLine{{Index: 1, Text: "first"}, {Index: 2, Text: "last"}}
	if !in.Captions.AcceptsTranslation(lines) || in.Captions.AcceptsTranslation(lines[:1]) {
		t.Fatal("译文数量校验异常")
	}
	lines[1].Index = 1
	if in.Captions.AcceptsTranslation(lines) {
		t.Fatal("译文重号未拒绝")
	}
	key = preview()
	cmd.ID, cmd.Parents, cmd.Value.Title = uuid.NewString(), []string{id}, "改版"
	write()
	if _, err := gate.Run(t.Context(), s, model, "account", key, in, uuid.NewString); err == nil || model.count.Load() != 0 {
		t.Fatal("资料变更后仍然外发")
	}
}
