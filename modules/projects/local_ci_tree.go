// 本地 CI 的文件证据只在内存计算。Git 可见内容与暂存区分别取证，不写临时索引、Git 对象或工作树文件。
package projects

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var errCITree = errors.New("不能完整核对本机工作树，请检查权限、文件变化、特殊文件或子模块")

// ciFile 接收 ctx（限时上下文）、root（受限根目录）、name（Git 相对路径）、remaining（剩余字节预算）和 buf（循环缓冲区）。
// 返回类型与内容摘要、实际字节数及读取错误。文件消失与空文件分开记录，链接按 Git 语义只检查链接本身，不读取链接指向的私有文件。
func ciFile(ctx context.Context, root *os.Root, name string, remaining int64, buf []byte) (string, int64, error) {
	path := filepath.FromSlash(name)
	if !filepath.IsLocal(path) {
		return "", 0, errCITree
	}
	info, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "missing", 0, nil
	}
	if err != nil {
		return "", 0, errCITree
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, e := root.Readlink(path)
		if e != nil {
			return "", 0, errCITree
		}
		return fmt.Sprintf("link:%x", sha256.Sum256([]byte(target))), 0, nil
	}
	if !info.Mode().IsRegular() || info.Size() > remaining {
		return "", 0, errCITree
	}
	file, err := root.Open(path)
	if err != nil {
		return "", 0, errCITree
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", 0, errCITree
	}
	sum := sha256.New()
	var size int64
	// 限制每次读取长度，取消或持续增长的文件不能拖住仓库锁。读取前后复核身份，拒绝读到一半被替换的结果。
	for {
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
		n, e := file.Read(buf)
		size += int64(n)
		if size > info.Size() {
			return "", 0, errCITree
		}
		sum.Write(buf[:n])
		if e == io.EOF {
			break
		}
		if e != nil {
			return "", 0, errCITree
		}
	}
	after, err := root.Lstat(path)
	if err != nil || !os.SameFile(info, after) || after.Mode() != info.Mode() || !after.ModTime().Equal(info.ModTime()) || size != info.Size() || after.Size() != size {
		return "", 0, errCITree
	}
	return fmt.Sprintf("%o:%x", info.Mode().Perm(), sum.Sum(nil)), size, nil
}

// ciTreeDigest 接收 ctx（限时请求）、dir（规范工作树根）和 common（公共 Git 目录），返回工作树摘要、文件数或错误。
// ls-files 的索引记录覆盖暂存内容，逐文件摘要覆盖相同长度、相同状态甚至相同时间戳的编辑。忽略文件和仓库外依赖不属于证据。
func ciTreeDigest(ctx context.Context, dir, common string) (string, int, error) {
	if os.Getenv("GIT_INDEX_FILE") != "" {
		return "", 0, errors.New("请切回当前工作树的标准索引")
	}
	raw, err := runGit(ctx, dir, "ls-files", "--stage", "--cached", "-z", "--")
	if err != nil || len(raw) > 32<<20 {
		return "", 0, errCITree
	}
	// 子模块及稀疏检出的目录不能用单个文件证明。即使子模块尚未初始化，也拒绝把缺失目录视作普通删除。
	for _, row := range bytes.Split(raw, []byte{0}) {
		if bytes.HasPrefix(row, []byte("160000 ")) {
			return "", 0, errCITree
		}
	}
	// 索引项和未跟踪路径必须分开读取。未跟踪文件名本身也能以索引行前缀开头，不能靠拆分制表符猜测路径。
	names, err := runGit(ctx, dir, "ls-files", "--cached", "--others", "--exclude-standard", "-z", "--")
	if err != nil || bytes.Count(names, []byte{0}) > 100000 {
		return "", 0, errCITree
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", 0, errCITree
	}
	defer root.Close()
	sum := sha256.New()
	fmt.Fprintf(sum, "projects.ci.tree.v1\x00%s\x00%s\x00%x\x00", dir, common, sha256.Sum256(raw))
	buf := make([]byte, 64<<10)
	remaining := int64(1 << 30)
	count := 0
	for _, name := range strings.Split(string(names), "\x00") {
		if name == "" {
			continue
		}
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
		part, n, e := ciFile(ctx, root, name, remaining, buf)
		if e != nil {
			return "", 0, e
		}
		fmt.Fprintf(sum, "%s\x00%s\x00", name, part)
		count++
		remaining -= n
	}
	// 枚举期间可能发生暂存、移除或新建未跟踪文件。使用同一格式复读清单，不将跨版本拼接的输入签为有效结果。
	latest, err := runGit(ctx, dir, "ls-files", "--stage", "--cached", "-z", "--")
	if err != nil || !bytes.Equal(raw, latest) {
		return "", 0, errCITree
	}
	current, err := runGit(ctx, dir, "ls-files", "--cached", "--others", "--exclude-standard", "-z", "--")
	if err != nil || !bytes.Equal(names, current) {
		return "", 0, errCITree
	}
	return fmt.Sprintf("%x", sum.Sum(nil)), count, nil
}
