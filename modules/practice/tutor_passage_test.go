// 在独立学习库模拟单条来源的版本许可。测试不连接真实来源、用户文件或模型服务。
package practice

import (
	"errors"
	"strings"
	"testing"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
)

// passageFixture 用可替换的来源版本模拟能力重读。本用例只在同步的预览和执行之间更换版本，无并发写。
type passageFixture struct {
	*Store
	stamp string
}

// CheckTutorPassage 接收本次选段 p，返回来源失效错误或成功。仅认可明确的出题许可，不将讲解推断为同意。
func (f *passageFixture) CheckTutorPassage(p domain.TutorPassage) error {
	if p.Purpose != "variation" || p.Source.Stamp != f.stamp {
		return errors.New("原件失效")
	}
	return nil
}

// TestPassageVariation 接收测试上下文 t，无返回值。检查授权互斥、最小化发送和执行前撤权，错误通过断言报告。
func TestPassageVariation(t *testing.T) {
	_, st := openTestPracticeStore(t)
	f := &passageFixture{Store: st, stamp: strings.Repeat("a", 64)}
	d := &tutorDouble{}
	g := &application.TutorGate{}
	defer g.Close()
	p := domain.TutorPassage{Source: domain.MaterialSource{Format: "notes", Mark: uuid.NewString(), Line: 1, Stamp: f.stamp}, Text: "有界队列需要处理写入过快的情况"}
	in := domain.TutorInput{Purpose: "variation", Text: "请生成应用题", Passage: &p, Source: &domain.TutorSource{Kind: "topic"}, Variants: &domain.VariationPlan{Kind: "short", Count: 1, Minutes: 5, Step: "数据", Difficulty: "进阶"}}
	for _, usage := range []string{"", "coach", "unknown"} {
		p.Purpose = usage
		if _, err := domain.BuildTutorPrompt(in, nil); err == nil {
			t.Fatalf("错误沿用用途 %q", usage)
		}
	}
	p.Purpose = "variation"
	in.Source.ID = uuid.NewString()
	if _, err := domain.BuildTutorPrompt(in, nil); err == nil {
		t.Fatal("允许夹带第二来源")
	}
	in.Source.ID = ""
	v, err := g.Preview(f, d, "a", uuid.NewString(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(v.Prompt.User, p.Text) || strings.Contains(v.Prompt.User, p.Source.Mark) || strings.Contains(v.Prompt.User, f.stamp) {
		t.Fatal("预览超出授权范围或缺少选段")
	}
	// 即使没有收到事件，发送前仍需查询当前版本。第二轮额外验证主动撤权能使已签发的票据失效。
	f.stamp = strings.Repeat("b", 64)
	if _, err = g.Run(t.Context(), f, d, "a", v.ID, in, uuid.NewString); err == nil || d.count.Load() != 0 {
		t.Fatal("原件改版后仍可发送")
	}
	p.Source.Stamp = f.stamp
	v, err = g.Preview(f, d, "a", uuid.NewString(), in)
	if err != nil {
		t.Fatal(err)
	}
	g.InvalidatePassages("notes")
	if _, err = g.Run(t.Context(), f, d, "a", v.ID, in, uuid.NewString); err == nil || d.count.Load() != 0 {
		t.Fatal("撤权后仍可发送")
	}
}
