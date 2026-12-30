// 传输用例仅操作本机临时文件，覆盖原路径替换、清单冲突和归档失败清理，不访问网络或真实目标。
package deployer

import (
	"archive/tar"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
)

// TestPackageTransferSnapshot 接收 t（*testing.T），无返回值。原归档被改写后，已核实的传输仍应使用原内容，
// 后续任务不能继续沿用原摘要。增量清单漂移、目标文件缺失或同名封存未被拒绝时失败。
func TestPackageTransferSnapshot(t *testing.T) {
	src, dir := t.TempDir(), t.TempDir()
	mustWriteFile(t, filepath.Join(src, "app"), "version-one")
	mustWriteFile(t, filepath.Join(src, ".manifest.json"), "不应出现在清单中")
	mappings := []deploymodel.ArtifactMapping{{Source: ".", Target: "."}}
	file := filepath.Join(dir, "source.tar.gz")
	manifest, n, err := PackMappingsToTarGz(src, mappings, nil, file)
	if err != nil || n != 1 || manifest["app"] == "" {
		t.Fatal("完整包清单错误", err)
	}
	digest, err := fileSHA256(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := PackMappingsToTarGz(src, mappings, nil, file); !errors.Is(err, os.ErrExist) {
		t.Fatal("同名包未拒绝覆盖", err)
	}
	a := deploymodel.Artifact{ID: "a", ProjectID: "p", Arch: "any", Version: "v1", FilePath: file, Manifest: manifest, SHA256: digest}
	frozen, err := preparePackageTransfer(t.Context(), &a, "p", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(frozen.FilePath)
	if frozen.ID != a.ID || frozen.FilePath == file || a.FilePath != file {
		t.Fatal("临时副本改变归档标识或复用原路径")
	}
	// 直接改写原文件也会改变硬链接。这里要求副本拥有独立字节，不能仅通过另一个文件名指向原件。
	if err := os.WriteFile(file, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := fileSHA256(frozen.FilePath); err != nil || got != digest {
		t.Fatal("全量传输内容被原路径改写", err)
	}
	if other, err := preparePackageTransfer(t.Context(), &a, "p", "amd64"); err == nil {
		_ = os.Remove(other.FilePath)
		t.Fatal("后续任务继续使用过期的包体摘要")
	}
	// 模拟等待连接期间调用方刷新清单。当前传输必须保留独立的文件指纹。
	manifest["app"] = "changed"
	if frozen.Manifest["app"] == "changed" {
		t.Fatal("传输仍共享可变清单")
	}
	changed := map[string]bool{"app": true}
	delta, err := BuildDeltaTarGz(frozen.FilePath, changed, frozen.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(delta)
	dst := t.TempDir()
	if err := extractTarGzLocal(delta, dst); err != nil {
		t.Fatal(err)
	}
	assertFileContent(t, filepath.Join(dst, "app"), "version-one")
	if _, err := BuildDeltaTarGz(frozen.FilePath, changed, map[string]string{"app": "wrong"}); !errors.Is(err, delivery.ErrReviewRequired) {
		t.Fatal("未拒绝与包内不符的清单", err)
	}
	if _, err := BuildDeltaTarGz(frozen.FilePath, map[string]bool{"missing": true}, frozen.Manifest); !errors.Is(err, delivery.ErrReviewRequired) {
		t.Fatal("增量包遗漏必须传输的成员", err)
	}
}

// TestPackageCloseFailure 接收 t（*testing.T），无返回值。模拟只写文件头、未写完整正文，
// 只有关闭归档流时才会发现短写。没有报告错误或仍保留半成品时失败。
func TestPackageCloseFailure(t *testing.T) {
	out, err := os.CreateTemp(t.TempDir(), "partial-*")
	if err != nil {
		t.Fatal(err)
	}
	// 接收 tw（*tar.Writer），返回文件头写入结果。故意不写入声明的一个字节。
	err = writePackageArchive(out, func(tw *tar.Writer) error {
		return tw.WriteHeader(&tar.Header{Name: "app", Size: 1})
	})
	if err == nil {
		t.Fatal("关闭失败未报告")
	}
	if _, err := os.Stat(out.Name()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("写入失败后仍留下半成品", err)
	}
}
