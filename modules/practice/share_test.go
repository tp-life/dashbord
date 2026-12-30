// 分享回归使用学习模块自己的临时库，真实检查统一事务和各类别的撤销保护，不触碰其他业务模块。
package practice

import (
	"testing"
	"time"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
)

// TestShareProtection 接收测试上下文，无返回值。故意让最后一笔回执失败，核对卡片、内容和各自的保护点均未提交，失败终止。
func TestShareProtection(t *testing.T) {
	wb, s := openTestPracticeStore(t)
	card := domain.PortableCard{Kind: "qa", Front: "等式", Back: "移项", Tags: []string{"初等"}}
	content := domain.LibraryContent{Kind: "course", Title: "演算步骤", Units: []domain.LibraryUnit{{Prompt: "解题", Reference: "移项"}}}
	items := []domain.ShareItem{(domain.ShareItem{Kind: "card", Card: &card}).Identified(), (domain.ShareItem{Kind: "library", Library: &content}).Identified()}
	now := time.Now()
	in := application.ShareImport{Deck: DefaultPracticeDeckID, Pack: domain.NewSharePack(items)}
	v, err := application.ImportShare(s, in, false, now)
	if err != nil {
		t.Fatal(err)
	}
	in.Token = v.Review.Token
	for _, r := range v.Review.Rows {
		in.Choices = append(in.Choices, domain.ShareChoice{Key: r.Key, Mode: "copy"})
	}
	// save 接收同一事务内的仓储，返回提交回执或业务错误。故障解除后沿用相同凭据，验证未留下半批内容。
	save := func(tx *Store) (application.ShareResult, error) { return application.ImportShare(tx, in, true, now) }
	// 临时库独占，不与其他测试共享。触发器只在本例提交的最后一步中断，不依赖外部计时或并发调度。
	if _, err = wb.DB().Exec("CREATE TRIGGER stop_share BEFORE INSERT ON practice_share_receipts BEGIN SELECT RAISE(ABORT,'interrupted'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = localWrite(s, save); err == nil {
		t.Fatal("未能中断回执提交")
	}
	rows, err := s.LibraryRows("")
	if err != nil || len(rows) != 0 {
		t.Fatal("内容库回滚失败", err)
	}
	cards, receipts, err := s.CardInventory(DefaultPracticeDeckID)
	if err != nil || len(cards)+len(receipts) != 0 {
		t.Fatal("卡片回滚失败", err)
	}
	if _, err = wb.DB().Exec("DROP TRIGGER stop_share"); err != nil {
		t.Fatal(err)
	}
	result, err := localWrite(s, save)
	if err != nil {
		t.Fatal(err)
	}
	cards, _, err = s.CardInventory(DefaultPracticeDeckID)
	if err != nil || len(cards) != 1 {
		t.Fatal(err, cards)
	}
	if _, err = s.AddPracticeCardReview(PracticeCardReview{CardID: cards[0].ID, Grade: "good"}); err != nil {
		t.Fatal(err)
	}
	// 撤销回调接收同一个事务仓储，返回拒绝原因。已有成绩应阻止整包撤销，保留所有后续记录。
	if _, err = localWrite(s, func(tx *Store) (application.ShareResult, error) {
		return application.UndoShare(tx, result.Receipt.ID, now)
	}); err == nil {
		t.Fatal("已评分卡仍被撤销")
	}
	rows, err = s.LibraryRows("")
	if err != nil || len(rows) != 1 || rows[0].Archived {
		t.Fatal("撤销失败影响了其他内容", err)
	}
}

// TestShareMerge 接收测试上下文，无返回值。核对同问同答仅补标签、同名异答不开放合并，以及预览后本地修订会阻止写入。
func TestShareMerge(t *testing.T) {
	_, s := openTestPracticeStore(t)
	local, err := s.SavePracticeCard(PracticeCard{Kind: "qa", Front: "同一术语", Back: "数学含义", Tags: []string{"原始"}})
	if err != nil {
		t.Fatal(err)
	}
	same := domain.PortableCard{Kind: "qa", Front: local.Front, Back: local.Back, Tags: []string{"新增"}}
	different := same
	different.Back = "日常含义"
	items := []domain.ShareItem{(domain.ShareItem{Kind: "card", Card: &same}).Identified(), (domain.ShareItem{Kind: "card", Card: &different}).Identified()}
	in := application.ShareImport{Deck: DefaultPracticeDeckID, Pack: domain.NewSharePack(items)}
	now := time.Now()
	v, err := application.ImportShare(s, in, false, now)
	if err != nil {
		t.Fatal(err)
	}
	a, b := v.Review.Rows[0], v.Review.Rows[1]
	if len(a.Targets) != 1 || b.Status != "conflict" || len(b.Targets) != 0 {
		t.Fatal(a, b)
	}
	in.Token = v.Review.Token
	in.Choices = []domain.ShareChoice{{Key: a.Key, Mode: "merge", Target: local.ID}, {Key: b.Key, Mode: "skip"}}
	// importValues 无参数，返回当前选择的提交错误。每次都使用新事务模拟另一端在预览后完成同步。
	importValues := func() error {
		// 提交回调接收事务仓储，返回回执或冲突原因，不影响失败前的本地正文。
		_, e := localWrite(s, func(tx *Store) (application.ShareResult, error) { return application.ImportShare(tx, in, true, now) })
		return e
	}
	local.Tags = append(local.Tags, "本机补充")
	if _, err = s.SavePracticeCard(*local); err != nil {
		t.Fatal(err)
	}
	if importValues() == nil {
		t.Fatal("本地变更后未要求重新预览")
	}
	v, err = application.ImportShare(s, in, false, now)
	if err != nil {
		t.Fatal(err)
	}
	in.Token = v.Review.Token
	if err = importValues(); err != nil {
		t.Fatal(err)
	}
	cards, err := s.ListPracticeCards("", "")
	if err != nil || len(cards) != 1 || len(cards[0].Tags) != 3 || cards[0].Back != local.Back {
		t.Fatal(cards, err)
	}
}

// TestShareScope 接收测试上下文，无返回值。即便清单摘要正确也必须拒绝敏感内容、未经允许的定位和非法结构。
func TestShareScope(t *testing.T) {
	for _, i := range []domain.ShareItem{
		{Kind: "library", Library: &domain.LibraryContent{Kind: "design"}},
		{Kind: "material", Material: &domain.PublicMaterial{Source: domain.MaterialSource{Format: "book", Page: 13}}},
		{Kind: "card", Card: &domain.PortableCard{Front: "文件位置：/Users/private/file"}},
		{Kind: "card", Card: &domain.PortableCard{Front: "不可转发的地址：https://example.test/?token=abc"}},
		{Kind: "card", Card: &domain.PortableCard{Front: "资源：../本机文件"}},
		{Kind: "exercise", Exercise: &domain.Exercise{Prompt: "token=abc"}},
		{Kind: "card", Card: &domain.PortableCard{}, Library: &domain.LibraryContent{}},
	} {
		if domain.NewSharePack([]domain.ShareItem{i.Identified()}).Check() == nil {
			t.Fatal("越权内容通过预检", i.Kind)
		}
	}
	for _, doc := range []string{`{"format":"x","format":"y"}`, `{"items":[{"history":[]}]}`, `{}{}`, `{"items":[{"card":{"front":"x","Front":"y"}}]}`} {
		if _, err := parseShare(doc); err == nil {
			t.Fatal("非法文件被接受", doc)
		}
	}
}
