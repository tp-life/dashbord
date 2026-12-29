// 标题与图标可选加密的路由、持久化和备份往返测试。
package notes

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/events"
)

// TestPhase5PrivateMetadataLifecycle 接收 t（*testing.T，测试上下文），无返回值。
// 经实际路由修改和读取页面，每一步直接核验数据库、历史与备份均没有未授权标题或图标。失败时终止用例。
func TestPhase5PrivateMetadataLifecycle(t *testing.T) {
	m, s := openPhase0TestModule(t)
	m.Events = events.New()
	router := chi.NewRouter()
	m.Mount(router)
	n, err := s.CreateNote(Note{Title: "绝密主标题", Icon: "🦉", Content: "正文"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := s.CreateNote(Note{ParentID: n.ID, Title: "绝密子标题", Icon: "🍒", Content: "子正文"})
	if err != nil {
		t.Fatal(err)
	}
	rev, _, err := s.SaveNoteRevision(n.ID, "绝密旧标题", "🎈", "旧正文", nil, "manual", "测试")
	if err != nil {
		t.Fatal(err)
	}
	path := "/notes/" + n.ID
	var session unlockedNote
	for _, op := range []struct{ suffix, params, title, icon string }{
		{"/lock", `{"password":"my-password","hide_metadata":true}`, "绝密主标题", "🦉"},
		{"/password", `{"password":"my-password","new_password":"different"}`, "绝密新标题", "🪭"},
		{"/unlock", `{"password":"different"}`, "绝密新标题", "🪭"},
	} {
		res := attachmentCall(router, "POST", path+op.suffix, op.params, "", "")
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &session) != nil || session.Note == nil || !session.Note.HideMetadata || session.Note.Title != op.title || session.Note.Icon != op.icon || session.Note.Content != "正文" {
			t.Fatalf("%s: %d %s", op.suffix, res.Code, res.Body)
		}
		for _, id := range []string{n.ID, child.ID} {
			stored, e := s.GetNote(id)
			if e != nil || stored.Title != hiddenNoteTitle || stored.Icon != "" || stored.Content != "" {
				t.Fatalf("公开信息未隐藏 %v %v", stored, e)
			}
		}
		blocked := attachmentCall(router, "PUT", path, `{"title":"覆盖标题"}`, "", "")
		if blocked.Code != 423 {
			t.Fatalf("未解锁编辑 %d %s", blocked.Code, blocked.Body)
		}
		detail := attachmentCall(router, "GET", path+"/revisions/"+rev.ID, "", session.Token, n.ID)
		if detail.Code != 200 || !bytes.Contains(detail.Body.Bytes(), []byte("绝密旧标题")) || !bytes.Contains(detail.Body.Bytes(), []byte("🎈")) {
			t.Fatalf("历史解密失败 %d %s", detail.Code, detail.Body)
		}
		bundle, e := NewNotesAdapter(s).ExportBackup(context.Background(), BackupExportOpts{Purpose: PurposeFullBackup, IncludeRevisions: true})
		if e != nil {
			t.Fatal(e)
		}
		raw, e := json.Marshal(bundle)
		if e != nil {
			t.Fatal(e)
		}
		for _, secret := range []string{"绝密", "🪭", "🎈", "🍒", "🦉"} {
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatalf("备份泄漏 %s", secret)
			}
		}
		// 直接核验序列化前的记录，避免 JSON 字节字段经过编码后误判为已加密。
		for _, rec := range bundle.Records {
			if bytes.Contains(rec.Payload, []byte("绝密")) {
				t.Fatalf("远端记录包含真实标题 %s", rec.EntityType)
			}
		}
		if op.suffix == "/password" {
			remote, st := openPhase0TestModule(t)
			if _, err := NewNotesAdapter(st).RestoreBackupWithAssets(context.Background(), bundle, RestoreBackupOpts{AssetsDir: remote.assetsDir}); err != nil {
				t.Fatal(err)
			}
			restored, text, _, _, err := remote.checkPassword(n.ID, "different")
			if err != nil || !restored.HideMetadata || restored.Title != "绝密新标题" || restored.Icon != "🪭" || text != "正文" {
				t.Fatalf("异机备份还原失败 %v %v", restored, err)
			}
		}
		if op.suffix == "/lock" {
			updated := attachmentCall(router, "PUT", path, `{"title":"绝密新标题","icon":"🪭"}`, session.Token, n.ID)
			if updated.Code != 200 || !bytes.Contains(updated.Body.Bytes(), []byte("绝密新标题")) {
				t.Fatalf("修改标题 %d %s", updated.Code, updated.Body)
			}
		}
	}
	removed := attachmentCall(router, "POST", path+"/lock/remove", `{"password":"different"}`, "", "")
	if removed.Code != 200 {
		t.Fatal(removed.Body)
	}
	restored, e := s.GetNote(n.ID)
	if e != nil || restored.Title != "绝密新标题" || restored.Icon != "🪭" || restored.Locked {
		t.Fatalf("未恢复页面 %v %v", restored, e)
	}
	old, _, e := s.GetNoteRevision(n.ID, rev.ID)
	if e != nil || old.Title != "绝密旧标题" || old.Icon != "🎈" || old.Content != "旧正文" {
		t.Fatalf("未恢复旧版本 %v %v", old, e)
	}
	// 默认不勾选时，检查旧版客户端仍可读取公开标题和不含新封装的正文密文。
	res := attachmentCall(router, "POST", path+"/lock", `{"password":"different"}`, "", "")
	stored, e := s.GetNote(n.ID)
	if res.Code != 200 || e != nil || stored.Title != "绝密新标题" || stored.Icon != "🪭" {
		t.Fatalf("默认锁定改变了标题 %v %v %s", stored, e, res.Body)
	}
}
