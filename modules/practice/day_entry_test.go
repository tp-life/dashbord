// 今日学习入口的隔离库检查。只检查界面提示所需的事实，不依赖用户的题库、网络或设备时间。
package practice

import (
	"testing"
	"time"
)

// TestFirstVisitHistory 接收测试环境 t（*testing.T），无返回值。某类历史单独存在时仍显示新用户引导则失败。
func TestFirstVisitHistory(t *testing.T) {
	// 每个子用例独占迁移后的临时库，单条插入无需外层事务。仅验证存在性，不解析或伪造有效成绩。
	for name, insert := range map[string]string{
		"资料":   "INSERT INTO practice_materials(id,material,body) VALUES('a','a','{}')",
		"知识关系": "INSERT INTO practice_relations(id,edge,body) VALUES('a','a','{}')",
		"实验":   "INSERT INTO practice_lab(id,project,seq,body) VALUES('a','a',1,'{}')",
		"研究":   "INSERT INTO practice_research(id,root,body) VALUES('a','a','{}')",
		"英语":   "INSERT INTO practice_language(id,root,body) VALUES('a','a','{}')",
		"学科":   "INSERT INTO practice_subject(id,parent,body) VALUES('a','','{}')",
		"内容库":  "INSERT INTO practice_library(id,parent,sensitive,body) VALUES('a','',0,'{}')",
	} {
		t.Run(name, func(t *testing.T) {
			wb, s := openTestPracticeStore(t)
			if !s.firstVisit() {
				t.Fatal("空库没有首次引导")
			}
			if _, err := wb.DB().Exec(insert); err != nil {
				t.Fatal(err)
			}
			if s.firstVisit() {
				t.Fatal("历史记录未被识别")
			}
		})
	}
}

// TestEmptyStudySource 接收测试环境 t（*testing.T），无返回值。空目录、只有付费题及已有公开题的提示不符时失败。
func TestEmptyStudySource(t *testing.T) {
	wb, s := openTestPracticeStore(t)
	m := &Module{Store: s}
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	// 测试库独占连接，逐次提交后读取可见状态，避免未提交的写事务阻塞单连接宿主。
	for _, step := range []struct{ sql, want string }{
		{"DELETE FROM practice_problems", "no_catalog"},
		{"INSERT INTO practice_problems(slug,paid_only) VALUES('paid',1)", "paid_only"},
		{"INSERT INTO practice_problems(slug,paid_only) VALUES('public',0)", "empty"},
	} {
		if _, err := wb.DB().Exec(step.sql); err != nil {
			t.Fatal(err)
		}
		if got := m.emptyStudySource(now); got != step.want {
			t.Fatalf("实际 %q，期望 %q", got, step.want)
		}
		if !s.firstVisit() {
			t.Fatal("仅下载题库不应改变首访状态")
		}
	}
}
