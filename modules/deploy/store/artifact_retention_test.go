// 本地归档仅由部署流水决定引用，测试使用临时部署库，不请求真实主机或写入项目存储。
package deploystore

import (
	"testing"
	"time"
)

// TestArtifactRetentionAfterRollback 接收 t（*testing.T，独立数据库），无返回值。
// 成功回滚不带产物号时仍须通过实际目录保护当前与前一正常包，自动和用户清理执行相同约束。
func TestArtifactRetentionAfterRollback(t *testing.T) {
	f := openFixture(t)
	if err := f.st.SyncUpsertDeployment(DeploymentSyncRow{ID: "d", ProjectID: "p", HostID: "h", CurrentRelease: "v1"}, false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"old", "one", "two", "pending", "pinned", "new"} {
		if _, err := f.st.CreateArtifact(Artifact{ID: id, ProjectID: "p", FilePath: id + ".tar.gz", Pinned: id == "pinned", BuildDigest: "config-" + id}); err != nil {
			t.Fatal(err)
		}
	}
	for i, r := range []Release{
		{ArtifactID: "old", Version: "v0", Action: "deploy", Status: "success"},
		{ArtifactID: "one", Version: "v1", Action: "deploy", Status: "success"},
		{ArtifactID: "two", Version: "v2", Action: "deploy", Status: "success"},
		{Version: "v1", Action: "rollback", Status: "success"},
		{ArtifactID: "pending", Version: "v3", Action: "deploy", Status: "unverified"},
	} {
		r.DeploymentID = "d"
		r.StartedAt = time.Unix(int64(i+1), 0).UTC()
		if _, err := f.st.CreateRelease(r); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"one", "two", "pending", "pinned"} {
		a, err := f.st.GetArtifact(id)
		if err != nil || a.Protection == "" || a.BuildDigest != "config-"+id {
			t.Fatalf("缺失保护或来源 %s %v", id, err)
		}
		if _, err = f.st.DeleteArtifact(id); err == nil {
			t.Fatalf("手动清理误删 %s", id)
		}
		if removed, err := f.st.DeleteExpiredArtifact(*a, 1); err != nil || removed {
			t.Fatalf("自动清理保护失效 %s %v", id, err)
		}
	}
	old, err := f.st.GetArtifact("old")
	if err != nil || old.References != 1 || old.Protection != "" {
		t.Fatalf("普通历史引用不应永久阻止清理 %v", err)
	}
	if removed, err := f.st.DeleteExpiredArtifact(*old, 1); err != nil || !removed {
		t.Fatalf("未释放过期归档 %v", err)
	}
}
