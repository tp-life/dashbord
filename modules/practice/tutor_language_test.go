// 生词和纠错授权覆盖单条不可变记录，不能因同词关联而附带其他练习。归档后旧预览必须失效。
package practice

import (
	"strings"
	"testing"
	"time"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
)

// TestTutorEnglishSource 接收测试环境 t，无返回值。跨词、错误题型、私有信息进入提示或归档后仍发起调用时失败。
func TestTutorEnglishSource(t *testing.T) {
	_, st := openTestPracticeStore(t)
	root := uuid.NewString()
	// save 接收独立语言记录 row，以单条事务模拟用户追加与另一端归档，无返回值，事务失败立即中止。
	save := func(row domain.LanguageEntry) {
		t.Helper()
		row.Root = root
		row.At = time.Now().Unix()
		if _, err := localWrite(st, func(s *Store) (bool, error) { return true, s.AppendLanguage(row) }); err != nil {
			t.Fatal(err)
		}
	}
	save(domain.LanguageEntry{ID: root, Kind: "word", Word: "cache", Sentence: "Use the cache.", Meaning: "私有释义", Source: "私有文章"})
	answer := uuid.NewString()
	save(domain.LanguageEntry{ID: answer, Kind: "writing", Answer: "A cache stores data.", Review: "私有自评"})
	listening := uuid.NewString()
	save(domain.LanguageEntry{ID: listening, Kind: "dictation", Answer: "cache"})
	gate := &application.TutorGate{}
	defer gate.Close()
	d := &tutorDouble{}
	src := &domain.TutorSource{Kind: "english", ID: root, Heads: []string{root}}
	in := domain.TutorInput{Purpose: "coach", Text: "请解释 cache", Mode: "quick", Source: src}
	if _, err := gate.Preview(st, d, "owner", uuid.NewString(), in); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{uuid.NewString(), listening} {
		src.Heads = []string{invalid}
		if _, err := gate.Preview(st, d, "owner", uuid.NewString(), in); err == nil {
			t.Fatal("接受了缺失或无关练习")
		}
	}
	src.Heads = []string{answer}
	in.Text = "请检查 A cache stores data."
	id := uuid.NewString()
	preview, err := gate.Preview(st, d, "owner", id, in)
	if err != nil || strings.Contains(preview.Prompt.User, "私有") || strings.Contains(preview.Prompt.User, "Use the cache.") || strings.Contains(preview.Prompt.User, root) {
		t.Fatal(preview, err)
	}
	save(domain.LanguageEntry{ID: uuid.NewString(), Kind: "archive"})
	if _, err = gate.Run(t.Context(), st, d, "owner", id, in, uuid.NewString); err == nil || d.count.Load() != 0 {
		t.Fatal("归档后继续执行旧授权", err)
	}
}
