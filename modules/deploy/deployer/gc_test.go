// 使用真实临时数据库和归档目录验证本机回收策略。
package deployer

import (
	"dashbord/modules/deploy/deploytest"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	"os"
	"path/filepath"
	"testing"
)

// TestArchiveRetention 验证保留数、钉选、使用中的包和未登记文件的隔离。
// 参数 t 为测试上下文，无返回值，数据库或文件断言失败时终止测试。
func TestArchiveRetention(t *testing.T) {
	st := deploytest.Open(t)
	e := Engine{Store: st, ArtifactsDir: t.TempDir()}
	p := &records.Project{ID: "demo", KeepReleases: 1}
	dir := filepath.Join(e.ArtifactsDir, p.ID)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	release := e.retainProject(p)
	for _, id := range []string{"unknown", "pinned", "old", "new"} {
		path := filepath.Join(dir, id+".tar.gz")
		if err := os.WriteFile(path, []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
		if id == "unknown" {
			continue
		}
		if _, err := e.archive(p, deploymodel.Artifact{ID: id, ProjectID: p.ID, FilePath: path, Pinned: id == "pinned"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.GetArtifact("old"); err != nil {
		t.Fatal(err)
	}
	release()
	list, err := st.ListArtifacts(p.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("清理后记录异常 %v %v", list, err)
	}
	for _, id := range []string{"unknown", "pinned", "new", "old"} {
		_, err := os.Stat(filepath.Join(dir, id+".tar.gz"))
		if id == "old" && !os.IsNotExist(err) || id != "old" && err != nil {
			t.Fatalf("文件状态异常 %s %v", id, err)
		}
	}
}
