// 使用真实临时数据库和归档目录验证本机回收策略。
package deployer

import (
	"os"
	"path/filepath"
	"testing"

	"dashbord/modules/deploy/deploytest"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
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
	release := e.RetainBatch(p)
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
	if err := e.RemoveArtifact("old"); err == nil {
		t.Fatal("批内尚未传输的包被手工清理")
	}
	release()
	if err := e.RemoveArtifact("pinned"); err == nil {
		t.Fatal("手动删除绕过钉选保护")
	}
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

// TestBatchPackagePreflight 接收 t（*testing.T，临时本机包），无返回值。跨平台误用、摘要变化或吞掉配置差异都判失败。
func TestBatchPackagePreflight(t *testing.T) {
	st := deploytest.Open(t)
	engine := Engine{Store: st, ArtifactsDir: t.TempDir()}
	p := &records.Project{ID: "demo", BuildCommand: "build"}
	a := buildConfigDigest(p, BuildOptions{}, "amd64", nil, nil)
	b := buildConfigDigest(p, BuildOptions{SkipBuild: true}, "amd64", nil, nil)
	if a == "" || a == b || a == buildConfigDigest(p, BuildOptions{}, "arm64", nil, nil) {
		t.Fatal("构建条件变化未进入配置摘要")
	}
	path := filepath.Join(engine.ArtifactsDir, "a.tar.gz")
	if err := os.WriteFile(path, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	digest, err := fileSHA256(path)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := st.CreateArtifact(deploymodel.Artifact{ProjectID: p.ID, Arch: "amd64", Version: "v1", FilePath: path, SHA256: digest, SizeBytes: 3})
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.CheckBatchPackages(t.Context(), p.ID, map[string]string{"amd64": saved.ID}); err != nil {
		t.Fatal(err)
	}
	altered := *saved
	altered.Manifest = nil
	if verifyPackage(t.Context(), &altered, p.ID, "amd64") == nil {
		t.Fatal("损坏的归档清单被当成空清单")
	}
	if err = engine.CheckBatchPackages(t.Context(), p.ID, map[string]string{"amd64": saved.ID, "darwin/amd64": saved.ID}); err == nil {
		t.Fatal("混合系统未拦截不兼容包")
	}
	if err = os.WriteFile(path, []byte("xyz"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = engine.CheckBatchPackages(t.Context(), p.ID, map[string]string{"amd64": saved.ID}); err == nil {
		t.Fatal("相同大小的归档被替换后仍通过预检")
	}
}
