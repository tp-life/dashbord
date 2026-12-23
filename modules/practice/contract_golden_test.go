package practice

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/practice/contract"
)

// The wire shape of every typed practice capability is locked (a .v1 capability only gains optional fields).
func TestContractGoldenJSON(t *testing.T) {
	golden := func(name string, v any) {
		t.Helper()
		moduletest.GoldenJSON(t, filepath.Join("testdata", "contract", name+".json"), v)
	}
	golden(contract.DueSummaryV1.ID+".req", contract.DueSummaryReq{At: time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)})
	golden(contract.DueSummaryV1.ID+".res", contractDueSummary(PlannerSummary{
		CardsDue: 4, Problems: []PlannerProblemRef{{Slug: "two-sum", Title: "两数之和", Difficulty: "Easy"}},
	}))
}
