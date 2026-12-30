// 实验点评只发送本人勾选并删改后的片段，任何改版都必须重新生成预览。
package practice

import (
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"strings"
	"testing"
	"time"
)

// TestTutorLabRevision 接收测试上下文 t，无返回值。核对旧预览不会外发，源码、评阅和项目标识不会追加进提示。
func TestTutorLabRevision(t *testing.T) {
	_, st := openTestPracticeStore(t)
	project := uuid.NewString()
	v := domain.LabRevision{ID: project, Project: project, Seq: 1, At: time.Now().Unix(), Notes: "私有评阅", Source: domain.LabSource{Title: "求和", Language: "go", Task: "求和", Files: []domain.LabFile{{Name: "main.go", Text: "私有代码"}}, Cases: []domain.LabCase{{Expected: "5", Check: true}}}}
	// save 接收单个不可变实验版本，在独立事务提交。任一写入错误中止测试，便于模拟另一个客户端的修改。
	save := func(row domain.LabRevision) {
		t.Helper()
		if _, err := localWrite(st, func(s *Store) (bool, error) { return true, s.AppendLab(row) }); err != nil {
			t.Fatal(err)
		}
	}
	save(v)
	g := &application.TutorGate{}
	defer g.Close()
	d := &tutorDouble{}
	id := uuid.NewString()
	in := domain.TutorInput{Purpose: "coach", Text: "我只想问求和", Mode: "source", Source: &domain.TutorSource{Kind: "lab", ID: project, Heads: []string{project}}}
	preview, err := g.Preview(st, d, "owner", id, in)
	if err != nil || strings.Contains(preview.Prompt.User, "私有") || strings.Contains(preview.Prompt.User, project) {
		t.Fatal(preview, err)
	}
	v.ID, v.Seq, v.Parents = uuid.NewString(), 2, []string{project}
	v.Source.Files[0].Text = "更新后"
	save(v)
	if _, err = g.Run(t.Context(), st, d, "owner", id, in, uuid.NewString); err == nil || d.count.Load() != 0 {
		t.Fatal("旧预览触发了模型请求", err)
	}
	in.Source.Heads = []string{v.ID}
	if _, err = g.Preview(st, d, "owner", uuid.NewString(), in); err != nil {
		t.Fatal(err)
	}
}
