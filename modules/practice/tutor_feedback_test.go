// 点评链路使用真实临时库和不可外发的模型替身，检查资料失效后不会沿用旧许可。
package practice

import (
	"strings"
	"testing"
	"time"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
)

// TestTutorFeedbackRecheck 接收测试上下文 t，无返回值。删除作答或夹带其他用途时必须阻止外发，违反时立即失败。
func TestTutorFeedbackRecheck(t *testing.T) {
	_, s := openTestPracticeStore(t)
	a, err := s.CreatePracticeAttempt(PracticeAttempt{Slug: "sample", Code: "不能附加的代码", Grade: "hard", FinishedAt: time.Now().Add(-time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	d := &tutorDouble{}
	var gate application.TutorGate
	defer gate.Close()
	in := domain.TutorInput{Purpose: "cause", Text: "没有考虑空数组", Source: &domain.TutorSource{Kind: "algorithm", ID: a.ID}}
	p, err := gate.Preview(s, d, "user", uuid.NewString(), in)
	if err != nil || p.Prompt.User != in.Text || strings.Contains(p.Prompt.User, "代码") {
		t.Fatal(p, err)
	}
	mixed := in
	mixed.Memories = []domain.MemoryRef{{ID: uuid.NewString()}}
	if _, err = gate.Preview(s, d, "user", uuid.NewString(), mixed); err == nil {
		t.Fatal("点评夹带未选资料")
	}
	if err = s.DeletePracticeAttempt(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = gate.Run(t.Context(), s, d, "user", p.ID, in, uuid.NewString); err == nil || d.count.Load() != 0 {
		t.Fatal("作答删除后仍发送", err)
	}
}
