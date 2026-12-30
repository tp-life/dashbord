// 学科随题目版本跨端传播。用真实学习接口、同步引擎与备份适配器核对并发改题，禁止修订改写已开卷的题面。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"dashbord/internal/store"
	"dashbord/modules/practice"
	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticePaperSubjects 接收测试上下文 t（*testing.T），无返回值。旧卷变动、分支丢失、快照不全或回环时失败。
func TestPracticePaperSubjects(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a := newPracticeDevice(t, "subjects-a", be)
	b := newPracticeDevice(t, "subjects-b", be)

	// syncDevice 接收测试设备 d（*testDevice），返回本轮传输记录数；引擎或模块失败时中止。
	syncDevice := func(d *testDevice) int {
		t.Helper()
		res, err := d.eng.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		m := res.Modules[store.SyncModPractice]
		if m.Error != "" {
			t.Fatal(m.Error)
		}
		return int(m.Pushed + m.Pulled)
	}
	// appendCommand 接收测试设备和训练操作（domain.DrillCommand）。通过正式写入口提交，返回版本号，写入失败时中止。
	appendCommand := func(d *testDevice, cmd domain.DrillCommand) string {
		t.Helper()
		cmd.ID = uuid.NewString()
		raw, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		router := chi.NewRouter()
		module := practice.Module{Store: d.st.PracticeStore()}
		module.Mount(router)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", "/practice/training", bytes.NewReader(raw)))
		if rec.Code != 200 {
			t.Fatal(rec.Code, rec.Body.String())
		}
		return cmd.ID
	}
	// revision 接收父版本号和学科名（string），返回同题不同分类的修订命令；根版本允许空父项，不读数据库。
	revision := func(parent, subject string) domain.DrillCommand {
		return domain.DrillCommand{Action: "exercise", Base: parent, Exercise: &domain.Exercise{
			Subject: subject, Kind: "blank", Prompt: "写出二进制 10 对应的十进制数", Key: "2", Hint: "按位展开", Reason: "最高位表示二的幂",
		}}
	}
	syncDevice(a)
	first := appendCommand(a, revision("", "数学"))
	appendCommand(a, domain.DrillCommand{Action: "start", Set: &domain.DrillSet{Title: "数字表达", Scene: "日常", Mode: "strict", Items: []string{first}}})
	syncDevice(a)
	syncDevice(b)
	// 两端离线修订同一题。题目版本分别保留，开卷时固定的标识始终指向原题。
	left := appendCommand(a, revision(first, "计算机基础"))
	right := appendCommand(b, revision(first, "数制转换"))
	syncDevice(a)
	syncDevice(b)
	syncDevice(a)
	if syncDevice(b) != 0 || syncDevice(a) != 0 {
		t.Fatal("题目修订反复上传")
	}
	ad := newPracticeAdapter(t, a.st)
	archive, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, "full_backup")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := ad.ExportAll(archive, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	c := newPracticeDevice(t, "subjects-restore", be)
	if _, err = newPracticeAdapter(t, c.st).RestoreSnapshot(ctx, rows, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*testDevice{a, b, c} {
		board, err := d.st.PracticeStore().DrillBoard()
		if err != nil {
			t.Fatal(err)
		}
		if len(board.Sessions) != 1 || board.Sessions[0].Current == nil || board.Sessions[0].Current.Subject != "数学" {
			t.Fatal("已开卷的学科被修订覆盖")
		}
		for id, subject := range map[string]string{first: "数学", left: "计算机基础", right: "数制转换"} {
			if q := board.Events[id].Exercise; q == nil || q.Subject != subject {
				t.Fatal("学科版本缺失", id, subject)
			}
		}
	}
}
