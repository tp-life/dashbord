// 个人导出、实时同步与备份使用同一组虚构数据。逐个切换本机授权，核查清单、实际正文及另一设备的恢复结果。
package practice

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestPersonalExport 接收测试上下文 t，无返回值。任一类别越权、清单提前泄露、同数量换版或撤权后下载成功即失败。
func TestPersonalExport(t *testing.T) {
	_, s := openTestPracticeStore(t)
	m := Module{Store: s, DraftOwner: func(*http.Request) string { return "owner" }}
	access, err := m.accessFor(httptest.NewRequest("GET", "/", nil))
	if err != nil || access == nil {
		t.Fatal(err)
	}
	iv, err := s.SavePracticeInterview(PracticeInterview{Kind: "design", Topic: "面试私有标题", Report: "面试私有报告"})
	if err != nil {
		t.Fatal(err)
	}
	card, err := s.SavePracticeCard(PracticeCard{Front: "私有衍生卡片", Back: "面试回答", SourceKind: "interview", SourceID: iv.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SavePracticeDraft("two-sum", "普通草稿内容"); err != nil {
		t.Fatal(err)
	}
	item, err := (domain.Memory{ID: uuid.NewString()}).Review(domain.MemoryFact{Text: "记忆私有正文", Category: "preference", Source: "本人确认", Purpose: "coach"}, uuid.NewString(), time.Now().Unix(), 7)
	if err != nil {
		t.Fatal(err)
	}
	// 使用真实事务同时记录修改与出站意图，不依赖先前运行留下的测试权限。
	if err = s.write(func(u *Store) error { return u.SaveMemory(item) }); err != nil {
		t.Fatal(err)
	}
	ad := NewPracticeAdapter(s)
	// grant 接收四个独立开关，写入本机权限，无返回值。只改变许可，不替换测试正文。
	grant := func(ivSync, ivBackup, memSync, memBackup bool) {
		t.Helper()
		if err := s.SavePracticeLocalSettings(PracticeLocalSettings{InterviewSync: ivSync, InterviewBackup: ivBackup, GoBinaryPath: "本机专属路径"}); err != nil {
			t.Fatal(err)
		}
		a := application.MemoryAccess{Enabled: true, Exchange: memSync, Backup: memBackup, Revision: uuid.NewString()}
		if err := s.write(func(u *Store) error { return u.SetMemoryAccess("owner", a) }); err != nil {
			t.Fatal(err)
		}
	}
	// check 接收输出文本和两个类别预期，无返回值。逐个判断衍生正文及本机专属字段，避免只看主记录数量。
	check := func(text string, interviews, memories bool) {
		t.Helper()
		if !strings.Contains(text, "普通草稿内容") || strings.Contains(text, "本机专属路径") || strings.Contains(text, access.Key) {
			t.Fatal("普通正文缺失或夹带本机字段")
		}
		for _, word := range []string{"面试私有标题", "面试私有报告", "私有衍生卡片"} {
			if strings.Contains(text, word) != interviews {
				t.Fatal("面试范围不符", word, interviews)
			}
		}
		if strings.Contains(text, "记忆私有正文") != memories {
			t.Fatal("记忆范围不符", memories)
		}
	}
	// post 接收范围、操作名、命令和期望状态码，返回复核标识或文件。错误、预览和拒绝时都不应包含正文。
	post := func(scope, op string, cmd personalRequest, status int) string {
		t.Helper()
		body, _ := json.Marshal(cmd)
		req := httptest.NewRequest("POST", "/settings/personal?op="+op, bytes.NewReader(body))
		req.Header.Set("X-Practice-Scope", scope)
		w := httptest.NewRecorder()
		m.handlePersonalExport(w, req)
		var out struct{ Preview, Document string }
		if w.Code != status || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal(op, w.Code, w.Body.String())
		}
		if status != 200 || op == "preview" {
			if strings.Contains(w.Body.String(), "私有") || strings.Contains(w.Body.String(), "普通草稿") || out.Document != "" {
				t.Fatal("预览或拒绝时泄露正文")
			}
			if status == 200 && out.Preview == "" {
				t.Fatal("未返回预览标识")
			}
			return out.Preview
		}
		return out.Document
	}
	// 各同步开关独立于备份。对每个组合同时比较普通同步、模块时间点及整机归档，排除共用一次导出造成的范围混淆。
	for mask := 0; mask < 16; mask++ {
		x, y, p, q := mask&1 != 0, mask&2 != 0, mask&4 != 0, mask&8 != 0
		grant(x, y, p, q)
		for _, kind := range []string{"sync", "module_snapshot", "full_backup"} {
			ctx := t.Context()
			if kind != "sync" {
				ctx, err = ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, kind)
				if err != nil {
					t.Fatal(mask, kind, err)
				}
			}
			rows, e := ad.ExportAll(ctx, syncer.ExportOpts{})
			if e != nil {
				t.Fatal(mask, kind, e)
			}
			text, e := personalFile(rows, domain.PersonalSelection{})
			if e != nil {
				t.Fatal(e)
			}
			if kind == "sync" {
				check(text, x, p)
				continue
			}
			check(text, y, q)
			// 双端恢复用四种完整备份范围。目标端必须拿回授权的正文，不能继承来源设备许可。
			if kind == "full_backup" && !x && !p {
				_, other := openTestPracticeStore(t)
				target := NewPracticeAdapter(other)
				if _, e = target.RestoreSnapshot(t.Context(), rows, syncer.ApplyOpts{}); e != nil {
					t.Fatal(mask, e)
				}
				local, e := other.GetPracticeLocalSettings()
				if e != nil || local.InterviewBackup || local.InterviewSync {
					t.Fatal("恢复了面试授权", e)
				}
				memory, e := other.MemoryAccess("owner")
				if e != nil || memory.Enabled || memory.Backup || memory.Exchange {
					t.Fatal("恢复了记忆授权", e)
				}
				restored, e := target.snapshot(t.Context(), true, "pre_restore_guard")
				if e != nil {
					t.Fatal(e)
				}
				doc, e := personalFile(restored, domain.PersonalSelection{})
				if e != nil {
					t.Fatal(e)
				}
				check(doc, y, q)
			}
		}
	}
	for _, i := range []bool{false, true} {
		for _, j := range []bool{false, true} {
			cmd := personalRequest{Selected: domain.PersonalSelection{Interviews: i, Memories: j}}
			cmd.Preview = post(access.Scope, "preview", cmd, 200)
			post(access.Scope, "download", cmd, 409)
			cmd.Reviewed = true
			check(post(access.Scope, "download", cmd, 200), i, j)
		}
	}
	cmd := personalRequest{Selected: domain.PersonalSelection{Interviews: true, Memories: true}, Reviewed: true}
	cmd.Preview = post(access.Scope, "preview", cmd, 200)
	post("另一个工作区", "download", cmd, 403)
	if err = s.SavePracticeDraft("two-sum", "同一编号新草稿"); err != nil {
		t.Fatal(err)
	}
	post(access.Scope, "download", cmd, 409)
	cmd.Preview = post(access.Scope, "preview", cmd, 200)
	grant(true, true, true, false)
	post(access.Scope, "download", cmd, 409)
	post(access.Scope, "preview", cmd, 409)
	grant(true, false, true, true)
	post(access.Scope, "download", cmd, 409)
	post(access.Scope, "preview", cmd, 409)
	// 不论另一端直接覆盖、字段合并还是本人采用旧冲突，都不能通过替换来源让私人卡面改按普通卡上传。
	forged := toCardPayload(*card)
	forged.SourceKind = "manual"
	remote := makeRec("card", card.ID, forged)
	if _, err = ad.ApplyRemote(t.Context(), remote, nil, syncer.ApplyOpts{}); !errors.Is(err, errCardPrivacy) {
		t.Fatal("同步跨过面试归属", err)
	}
	if err = ad.ApplyConflictPayload(t.Context(), "card", card.ID, remote.Payload, false, syncer.ApplyOpts{}); !errors.Is(err, errCardPrivacy) {
		t.Fatal("冲突裁决跨过面试归属", err)
	}
	after, err := s.GetPracticeCard(card.ID)
	if err != nil || after.SourceKind != "interview" || after.Front != card.Front {
		t.Fatal("拒绝后卡面被更改", err)
	}
}
