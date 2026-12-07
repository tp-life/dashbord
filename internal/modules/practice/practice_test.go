package practice

import (
	"context"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
)

func TestReplaySM2_OrderInvariantAndProgression(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	evs1 := []ReviewEvent{
		{ID: "a", At: t0, Grade: "good"},
		{ID: "b", At: t0.Add(24 * time.Hour), Grade: "good"},
		{ID: "c", At: t0.Add(7 * 24 * time.Hour), Grade: "easy"},
		{ID: "d", At: t0.Add(20 * 24 * time.Hour), Grade: "again"},
	}
	// Reversed order must replay identically
	evs2 := []ReviewEvent{evs1[3], evs1[1], evs1[0], evs1[2]}

	s1 := ReplaySM2(evs1)
	s2 := ReplaySM2(evs2)
	if s1.Reps != s2.Reps || s1.Lapses != s2.Lapses || s1.Interval != s2.Interval || s1.Ease != s2.Ease {
		t.Fatalf("SM-2 replay differed by order: %+v vs %+v", s1, s2)
	}
	if s1.Reps != 0 || s1.Lapses != 1 || s1.Interval != 1 {
		t.Fatalf("unexpected final state after lapse: %+v", s1)
	}
	if s1.Ease < 1.3 {
		t.Fatalf("ease dropped below 1.3: %v", s1.Ease)
	}
}

func TestEnforceGradeCapAndClozeParsing(t *testing.T) {
	if g := EnforceGradeCap("easy", 1, false); g != "hard" {
		t.Fatalf("hints should cap grade to hard, got %s", g)
	}
	if g := EnforceGradeCap("easy", 0, true); g != "again" {
		t.Fatalf("answer should cap grade to again, got %s", g)
	}
	clozes := ParseClozeIndices("Raft 使用 {{c1::随机选举超时}} 避免 {{c2::分票}}，并在 {{c1::任期}} 递增时重置投票。")
	if len(clozes) != 2 || clozes[0] != 1 || clozes[1] != 2 {
		t.Fatalf("unexpected cloze indices: %v", clozes)
	}
}

func TestCompareOutputs_FloatAndUnordered(t *testing.T) {
	if !CompareOutputs("3.14159", "3.141592", false, 1e-5) {
		t.Fatal("expected float within tolerance to match")
	}
	if !CompareOutputs("[[\"bat\"],[\"nat\",\"tan\"],[\"ate\",\"eat\",\"tea\"]]", "[[\"tea\",\"ate\",\"eat\"],[\"tan\",\"nat\"],[\"bat\"]]", true, 1e-5) {
		t.Fatal("expected unordered nested slices to match")
	}
	if CompareOutputs("[1,2]", "[2,1]", false, 1e-5) {
		t.Fatal("ordered mismatch should fail")
	}
}

func TestLocalGoRunner_ScalarListTreeDesignAndCompileError(t *testing.T) {
	workDir := t.TempDir()
	ctx := context.Background()

	// 1. Scalar + slice: twoSum
	meta1, err := ParseMetaData(`{"name":"twoSum","params":[{"name":"nums","type":"integer[]"},{"name":"target","type":"integer"}],"return":{"type":"integer[]"}}`)
	if err != nil {
		t.Fatal(err)
	}
	code1 := `func twoSum(nums []int, target int) []int {
	fmt.Println("debug-hi")
	m := map[int]int{}
	for i, x := range nums {
		if j, ok := m[target-x]; ok {
			return []int{j, i}
		}
		m[x] = i
	}
	return nil
}`
	r1, err := RunCases(ctx, "", workDir, meta1, code1, []TestCase{
		{Name: "s1", Input: "[2,7,11,15]\n9", Expected: "[0,1]"},
		{Name: "s2", Input: "[3,2,4]\n6", Expected: "[1,2]"},
	}, RunOptions{})
	if err != nil || !r1.PassedAll || r1.PassedCount != 2 {
		t.Fatalf("twoSum failed: err=%v res=%+v", err, r1)
	}
	if !strings.Contains(r1.Cases[0].Stdout, "debug-hi") {
		t.Fatalf("expected fmt.Println debug output captured, got %q", r1.Cases[0].Stdout)
	}

	// 2. ListNode: reverseList
	meta2, _ := ParseMetaData(`{"name":"reverseList","params":[{"name":"head","type":"ListNode"}],"return":{"type":"ListNode"}}`)
	code2 := `func reverseList(head *ListNode) *ListNode {
	var prev *ListNode
	for head != nil {
		next := head.Next
		head.Next = prev
		prev = head
		head = next
	}
	return prev
}`
	r2, err := RunCases(ctx, "", workDir, meta2, code2, []TestCase{
		{Name: "l1", Input: "[1,2,3,4,5]", Expected: "[5,4,3,2,1]"},
	}, RunOptions{})
	if err != nil || !r2.PassedAll {
		t.Fatalf("reverseList failed: err=%v res=%+v", err, r2)
	}

	// 3. TreeNode: invertTree
	meta3, _ := ParseMetaData(`{"name":"invertTree","params":[{"name":"root","type":"TreeNode"}],"return":{"type":"TreeNode"}}`)
	code3 := `func invertTree(root *TreeNode) *TreeNode {
	if root == nil { return nil }
	root.Left, root.Right = invertTree(root.Right), invertTree(root.Left)
	return root
}`
	r3, err := RunCases(ctx, "", workDir, meta3, code3, []TestCase{
		{Name: "t1", Input: "[4,2,7,1,3,6,9]", Expected: "[4,7,2,9,6,3,1]"},
	}, RunOptions{})
	if err != nil || !r3.PassedAll {
		t.Fatalf("invertTree failed: err=%v res=%+v", err, r3)
	}

	// 4. Design class: MinStack
	meta4, _ := ParseMetaData(`{"classname":"MinStack","constructor":{"params":[]},"methods":[{"name":"push","params":[{"name":"val","type":"integer"}],"return":{"type":"void"}},{"name":"pop","params":[],"return":{"type":"void"}},{"name":"top","params":[],"return":{"type":"integer"}},{"name":"getMin","params":[],"return":{"type":"integer"}}],"systemdesign":true}`)
	code4 := `type MinStack struct { s, m []int }
func Constructor() MinStack { return MinStack{} }
func (this *MinStack) Push(val int) {
	this.s = append(this.s, val)
	if len(this.m) == 0 || val < this.m[len(this.m)-1] { this.m = append(this.m, val) } else { this.m = append(this.m, this.m[len(this.m)-1]) }
}
func (this *MinStack) Pop() { this.s = this.s[:len(this.s)-1]; this.m = this.m[:len(this.m)-1] }
func (this *MinStack) Top() int { return this.s[len(this.s)-1] }
func (this *MinStack) GetMin() int { return this.m[len(this.m)-1] }`
	r4, err := RunCases(ctx, "", workDir, meta4, code4, []TestCase{
		{Name: "d1", Input: "[\"MinStack\",\"push\",\"push\",\"push\",\"getMin\",\"pop\",\"top\",\"getMin\"]\n[[],[-2],[0],[-3],[],[],[],[]]", Expected: "[null,null,null,null,-3,null,0,-2]"},
	}, RunOptions{})
	if err != nil || !r4.PassedAll {
		t.Fatalf("MinStack failed: err=%v res=%+v", err, r4)
	}

	// 5. Compile error line mapping
	badCode := "func twoSum(nums []int, target int) []int {\n\tx := undefinedVar\n\treturn []int{x}\n}"
	r5, err := RunCases(ctx, "", workDir, meta1, badCode, []TestCase{{Input: "[1,2]\n3", Expected: "[0,1]"}}, RunOptions{})
	if err != nil || r5.CompileOK || len(r5.CompileErrors) == 0 || r5.CompileErrors[0].Line != 2 {
		t.Fatalf("expected compile error mapped to line 2, got err=%v res=%+v", err, r5)
	}

	// 6. Per-case timeout
	infCode := "func twoSum(nums []int, target int) []int { for {} }"
	r6, err := RunCases(ctx, "", workDir, meta1, infCode, []TestCase{{Input: "[1,2]\n3", Expected: "[0,1]"}}, RunOptions{CaseTimeout: 300 * time.Millisecond})
	if err != nil || !r6.CompileOK || len(r6.Cases) != 1 || !r6.Cases[0].TimedOut {
		t.Fatalf("expected timeout on infinite loop, got err=%v res=%+v", err, r6)
	}
}

func TestCardsMarkdownAndTSV(t *testing.T) {
	md := `Q: Raft 为什么需要随机选举超时？
A: 避免多个 Follower 同时发起选举造成分票。
Tags: 分布式, Raft

---

Q: CAP 定理中的 {{c1::P}} 表示分区容错。
A: Partition Tolerance`
	cards := ParseCardsMarkdown(md)
	if len(cards) != 2 || cards[0].Kind != "qa" || cards[1].Kind != "cloze" || len(cards[0].Tags) != 2 {
		t.Fatalf("unexpected markdown parse: %+v", cards)
	}

	tsv := "#separator:tab\nWhat is LSM-Tree?\tLog-Structured Merge-Tree\tstorage db\n"
	tc := ParseCardsAnkiTSV(tsv)
	if len(tc) != 1 || tc[0].Front != "What is LSM-Tree?" || len(tc[0].Tags) != 2 {
		t.Fatalf("unexpected tsv parse: %+v", tc)
	}
}

func TestDeterministicTodayPicker(t *testing.T) {
	st1, err := store.Open(t.TempDir()+"/a.db", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st1.Close()
	st2, err := store.Open(t.TempDir()+"/b.db", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()

	fixed := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	m1 := New(st1, nil, nil, nil, t.TempDir())
	m2 := New(st2, nil, nil, nil, t.TempDir())
	m1.Now = func() time.Time { return fixed }
	m2.Now = func() time.Time { return fixed }

	p1 := m1.buildTodayPlan(fixed)
	p2 := m2.buildTodayPlan(fixed)
	if len(p1.Items) != 2 || len(p2.Items) != 2 {
		t.Fatalf("expected 2 daily items, got %d and %d", len(p1.Items), len(p2.Items))
	}
	for i := range p1.Items {
		if p1.Items[i].Slug != p2.Items[i].Slug {
			t.Fatalf("non-deterministic today pick at %d: %s vs %s", i, p1.Items[i].Slug, p2.Items[i].Slug)
		}
	}
}
