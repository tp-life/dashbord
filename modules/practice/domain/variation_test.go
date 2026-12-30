// 验证变式出题的授权范围、批次格式和独立复测。全部使用内存事件，不读数据库或调用外部服务。
package domain

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestVariationPlan 接收测试上下文 t，无返回值。原始标识被外发、层次溢出或无法判分的题目通过校验均立即失败。
func TestVariationPlan(t *testing.T) {
	id := strings.Repeat("a", 36)
	plan := VariationPlan{Step: "边界", Count: 3, Kind: "blank", Difficulty: "进阶", Minutes: 5}
	input := TutorInput{Purpose: "variation", Source: &TutorSource{Kind: "variation", ID: id, Heads: []string{id}}, Text: "核对容量", Variants: &plan}
	prompt, err := BuildTutorPrompt(input, nil)
	if err != nil || prompt.User != input.Text || strings.Contains(prompt.System, id) || !strings.Contains(prompt.System, "边界、场景、组合") {
		t.Fatal(prompt, err)
	}
	rows := []Exercise{}
	for _, title := range []string{"边界 条件", "实际使用", "综合判断"} {
		rows = append(rows, Exercise{Kind: "blank", Prompt: title, Key: "2", Hint: "考虑剩余容量", Reason: "用容量减去已用部分"})
	}
	if err := plan.CheckCandidates(rows); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Exercise{
		{Kind: "blank", Prompt: "边界   条件", Key: "1", Hint: "留意边界", Reason: "剩余"},
		{Kind: "judge", Prompt: "成立吗", Key: "对", Hint: "留意边界", Reason: "成立"},
		{Kind: "blank", Prompt: "有几项", Key: "2", Hint: "2", Reason: "剩余"},
	} {
		rows[2] = bad
		if plan.CheckCandidates(rows) == nil {
			t.Fatal("错误题组通过", bad)
		}
	}
	if plan.CheckCandidates(rows[:1]) == nil {
		t.Fatal("数量不符")
	}
	plan.Count = 4
	if _, err := BuildTutorPrompt(input, nil); err == nil {
		t.Fatal("超出层次")
	}
	plan.Count = 1
	input.Access = id
	if _, err := BuildTutorPrompt(input, nil); err == nil {
		t.Fatal("夹带长期记忆许可")
	}
	input.Access = ""
	input.Source.Kind = "drill"
	if _, err := BuildTutorPrompt(input, nil); err == nil {
		t.Fatal("混用错因和变式授权")
	}
}

// TestVariationVersions 接收测试上下文 t，无返回值。版本漂移、未交卷出题、伪造关系、并发失败被误关闭均会中止测试。
func TestVariationVersions(t *testing.T) {
	var rows []DrillEvent
	board, _ := ReplayDrills(nil)
	now := time.Unix(2000000000, 0)
	// add 接收一条预期合法的命令，返回操作号。每次倒序重放并检查完整性，避免依赖传输次序。
	add := func(cmd DrillCommand) string {
		t.Helper()
		cmd.ID = fmt.Sprintf("12345678-abcd-4000-8000-%012d", len(rows))
		e, err := board.Next(cmd, now.Unix())
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, e)
		reverse := slices.Clone(rows)
		slices.Reverse(reverse)
		board, err = ReplayDrills(reverse)
		if err != nil || board.Incomplete {
			t.Fatal("重放失败", err)
		}
		board.ResolveReviews(nil, now)
		return e.ID
	}
	// question 接收题面，返回可判分的填空题指针，无异常。
	question := func(title string) *Exercise {
		return &Exercise{Kind: "blank", Prompt: title, Key: "1", Hint: "考虑上限", Reason: "只剩一项"}
	}
	// train 接收固定版本集合，返回严格训练的操作号，失败由 add 报告。
	train := func(ids ...string) string {
		return add(DrillCommand{Action: "start", Set: &DrillSet{Title: "训练", Mode: "strict", Scene: "容量", Items: ids}})
	}
	// submit 接收上一步标识和答案，返回新作答号，失败由 add 报告。
	submit := func(base, answer string) string {
		return add(DrillCommand{Action: "submit", Base: base, Answer: answer, Raw: "good"})
	}
	a := add(DrillCommand{Action: "exercise", Exercise: question("容量")})
	b := add(DrillCommand{Action: "exercise", Exercise: question("剩余")})
	origin := submit(train(a, b), "0")
	v := &Variation{Origin: origin, Head: origin, Step: "边界", Difficulty: "基础", Minutes: 4}
	draft := DrillCommand{ID: strings.Repeat("v", 36), Action: "exercise", Exercise: question("边界值"), Variation: v}
	if _, err := board.Next(draft, now.Unix()); err == nil {
		t.Fatal("提前出题")
	}
	submit(origin, "1")
	first := add(draft)
	if _, err := board.Next(draft, now.Unix()); err == nil {
		t.Fatal("重复入库")
	}
	open := train(first)
	second := add(DrillCommand{Action: "exercise", Base: first, Exercise: question("边界值修订")})
	firstAnswer := submit(open, "1")
	if s := board.Attempts[firstAnswer]; s.Question.ID != first || s.Status != "assisted" || !s.Previewed {
		t.Fatal("旧卷换版或未限制首练", s)
	}
	x := submit(train(second), "1")
	y := submit(train(second), "0")
	g := board.VariationGroups()
	if len(g) != 1 || !slices.Equal(g[0].Items, []string{second}) || !slices.Equal(g[0].Retry, []string{y}) || !board.Attempts[x].Previewed {
		t.Fatal("版本继承或并发复测异常", g)
	}
	// 每次只消除一条明确指向的失败。旧版和原题必须保持独立，全部消除后新失败再次生成推荐。
	for _, expected := range []string{y, x} {
		current := board.VariationGroups()
		if len(current) != 1 || !slices.Equal(current[0].Retry, []string{expected}) {
			t.Fatal("复测分支丢失", current)
		}
		submit(add(DrillCommand{Action: "start", Set: &DrillSet{Title: "复测", Mode: "retest", Scene: "容量", Items: current[0].Items, Retry: current[0].Retry}}), "1")
	}
	if len(board.VariationGroups()) != 0 || board.Attempts[origin].Resolved || board.Attempts[firstAnswer].Resolved {
		t.Fatal("原题或旧版被误解除")
	}
	submit(train(second), "0")
	if len(board.VariationGroups()) != 1 {
		t.Fatal("失败未重开")
	}
	partial, err := ReplayDrills([]DrillEvent{board.Events[first]})
	if err != nil || !partial.Incomplete || len(partial.VariationGroups()) != 0 {
		t.Fatal("缺失来源时错误推荐", err)
	}
}
