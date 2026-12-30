// 导师交付只使用本机模型替身。账本成功与允许交付是独立事实，不能靠重放已失效的许可返回旧模型内容。
package practice

import (
	"strings"
	"testing"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
)

// changingTutorStore 嵌入学习仓储，在账本写入完成后模拟另一页面切换模型，不依赖睡眠或真实网络。
type changingTutorStore struct {
	*Store
	model *tutorDouble
}

// EndTutor 接收用户 owner（string）及调用记录 call（application.TutorCall），返回真实结算错误。
// 仅在单次条件更新提交后改变配置指纹，确保不在事务中执行额外回调。
func (s *changingTutorStore) EndTutor(owner string, call application.TutorCall) error {
	if err := s.Store.EndTutor(owner, call); err != nil {
		return err
	}
	s.model.version.Add(1)
	return nil
}

// TestTutorDeliveryChange 接收测试上下文 t（*testing.T），无返回值。即使模型切回原配置也不得读回已丢弃的内容或重复计费。
func TestTutorDeliveryChange(t *testing.T) {
	_, st := openTestPracticeStore(t)
	model := &tutorDouble{}
	repo := &changingTutorStore{Store: st, model: model}
	gate := &application.TutorGate{}
	defer gate.Close()
	in := domain.TutorInput{Purpose: "coach", Mode: "socratic", Text: "如何判断链表有环"}
	p, err := gate.Preview(repo, model, "student", uuid.NewString(), in)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if out, err := gate.Run(t.Context(), repo, model, "student", p.ID, in, uuid.NewString); err == nil || out.Reply != nil {
			t.Fatal("交付了失效内容", out, err)
		}
		model.version.Store(0)
	}
	rows, err := st.tutorCalls("student", false)
	if err != nil || len(rows) != 1 || rows[0].Input != 7 || rows[0].Output != 8 || model.count.Load() != 1 {
		t.Fatal(rows, err)
	}
}

// TestTutorModeConsent 接收测试上下文 t（*testing.T），无返回值。验证九种教学模式分别预览、按用户和内容隔离回执。
// 只切换表达方式，输入资料不变。未知模式、异账号、换模式取回执或停止后继续执行时，必须拒绝且不能增加调用次数。
func TestTutorModeConsent(t *testing.T) {
	_, st := openTestPracticeStore(t)
	model := &tutorDouble{}
	gate := &application.TutorGate{}
	defer gate.Close()
	modes := []string{"socratic", "feynman", "principles", "analogy", "practice", "source", "interviewer", "strict", "quick"}
	systems := map[string]bool{}
	var user string
	for i, mode := range modes {
		in := domain.TutorInput{Purpose: "coach", Mode: mode, Text: "解释缓存失效"}
		p, err := gate.Preview(st, model, "a", uuid.NewString(), in)
		if err != nil || p.Prompt.System == "" || systems[p.Prompt.System] || !strings.Contains(p.Prompt.User, in.Text) || i != 0 && p.Prompt.User != user {
			t.Fatal(mode, err)
		}
		systems[p.Prompt.System] = true
		user = p.Prompt.User
		for range 2 {
			out, err := gate.Run(t.Context(), st, model, "a", p.ID, in, uuid.NewString)
			if err != nil || out.Reply == nil {
				t.Fatal(mode, err)
			}
		}
		// denied 接收身份 owner（string）和待核对的输入 request（domain.TutorInput），无返回值。重用错误范围即终止。
		denied := func(owner string, request domain.TutorInput) {
			t.Helper()
			out, err := gate.Run(t.Context(), st, model, owner, p.ID, request, uuid.NewString)
			if err == nil || out.Reply != nil || model.count.Load() != int32(i+1) {
				t.Fatal("回执隔离失败", mode, err)
			}
		}
		denied("b", in)
		changed := in
		changed.Mode = modes[(i+1)%len(modes)]
		denied("a", changed)
		denied("a", in)
	}
	if _, err := gate.Preview(st, model, "a", uuid.NewString(), domain.TutorInput{Purpose: "coach", Mode: "unknown", Text: "问题"}); err == nil {
		t.Fatal("接受了未知教学方式")
	}
}
