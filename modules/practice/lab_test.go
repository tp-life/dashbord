// 实验室保存验证只需本机签发摘要。无容器时也要验证输入绑定、过期撤销和凭据的工作区隔离。
package practice

import (
	"testing"
	"time"

	"dashbord/modules/practice/domain"
)

// TestLabReceipt 接收测试上下文，无返回值。修改单行、题面、用例或身份后旧凭据仍可使用时失败，不需要宿主执行程序。
func TestLabReceipt(t *testing.T) {
	now := time.Unix(1800000000, 0)
	// 时钟回调无参数，始终返回当前模拟时间，无错误。避免等待真实凭据过期。
	m := Module{Now: func() time.Time { return now }}
	src := domain.LabSource{Title: "求和", Language: "go", Files: []domain.LabFile{{Name: "main.go", Text: "原文"}}, Cases: []domain.LabCase{{Expected: "5", Check: true}}}
	ex := domain.LabEvidence{Digest: src.Digest(), Runner: "fixture", At: now.Unix(), Status: "passed", Passed: 1, Total: 1}
	token := m.issueLab("甲", ex)
	// reject 接收身份和验证输入，无返回值。任一不匹配必须在探测引擎之前被拒绝，防止旧结果冒充本次执行。
	reject := func(scope string, source domain.LabSource) {
		t.Helper()
		proof, err := m.labProof(t.Context(), scope, labCommand{Token: token, Source: source})
		if proof != nil || err == nil || err.Error() != "输入、工作区或运行凭据已变化，请重新运行或仅保存源码" {
			t.Fatal(proof, err)
		}
	}
	reject("乙", src)
	other := src
	other.Task = "题目版本改变"
	reject("甲", other)
	other = src
	other.Files = []domain.LabFile{{Name: "main.go", Text: "原文\n改一行"}}
	reject("甲", other)
	other = src
	other.Cases = []domain.LabCase{{Expected: "4", Check: true}}
	reject("甲", other)
	now = now.Add(6 * time.Hour)
	reject("甲", src)
	if p, err := m.labProof(t.Context(), "甲", labCommand{Source: src}); p != nil || err != nil {
		t.Fatal("人工评阅被阻止", err)
	}
}

// TestLabObserved 接收测试上下文，无返回值。旧题库仅有未核对输出时不能签发成绩，存在真正失败时仍须保留失败事实。
func TestLabObserved(t *testing.T) {
	m := Module{}
	r := RunResult{Supported: true, CompileOK: true, TotalCount: 2, PassedCount: 1, Cases: []CaseResult{{Passed: true}, {Observed: true}}}
	if m.issueRun([32]byte{}, "v1", 1, &r) != "" {
		t.Fatal("未核对输出却登记了成绩")
	}
	r.Cases[0] = CaseResult{Error: "运行异常"}
	r.PassedCount = 0
	if m.issueRun([32]byte{}, "v1", 1, &r) == "" {
		t.Fatal("观察用例掩盖运行失败")
	}
}
