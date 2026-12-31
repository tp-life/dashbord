// 工作流文件只属于本机工作树，随用户的 Git 操作交付。文件内容、目录句柄和临时副本均不进入项目同步或备份。
package projects

import (
	"errors"
	"io"
	"net/http"
	"os"
	"syscall"

	"github.com/google/uuid"
)

var errCIFileChanged = errors.New("工作流目录、文件或操作权限已变化，请重新读取")

// openCIDirectory 接收 dir（string，本机工作树）和 createFor（os.FileInfo，允许创建缺失目录的原工作树，只读传 nil）。
// 返回由调用方关闭的 *os.Root。目录不可读、遇到链接或打开期间被替换时返回错误。
// 分层打开并核实目录对象，避免项目中的链接把工作流读写转到其他目录，后续操作只使用最终目录的句柄。
func openCIDirectory(dir string, createFor os.FileInfo) (*os.Root, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	// 创建目录之前，先核对已经打开的工作树对象。即使外部工具随后把项目路径改成链接也不会跟过去。
	if createFor != nil {
		actual, err := root.Stat(".")
		if err != nil || !os.SameFile(createFor, actual) {
			root.Close()
			return nil, errCIFileChanged
		}
	}
	for _, part := range []string{".github", "workflows"} {
		before, err := root.Lstat(part)
		if createFor != nil && errors.Is(err, os.ErrNotExist) {
			if err = root.Mkdir(part, 0755); err == nil || errors.Is(err, os.ErrExist) {
				before, err = root.Lstat(part)
			}
		}
		if err != nil || !before.IsDir() {
			root.Close()
			if errors.Is(err, os.ErrNotExist) {
				return nil, os.ErrNotExist
			}
			return nil, errCIFileChanged
		}
		child, err := root.OpenRoot(part)
		root.Close()
		if err != nil {
			return nil, errCIFileChanged
		}
		actual, err := child.Stat(".")
		if err != nil || !os.SameFile(before, actual) {
			child.Close()
			return nil, errCIFileChanged
		}
		root = child
	}
	return root, nil
}

// readCIFile 接收 root（*os.Root，已核对的工作流目录）与 name（string，单个文件名）。
// 返回完整内容。拒绝链接、特殊文件、超过 512 KiB 的文件及读取错误，避免把截断的内容交给编辑器再覆盖原文件。
func readCIFile(root *os.Root, name string) ([]byte, error) {
	if err := validWorkflowFile(name); err != nil {
		return nil, err
	}
	// 受限根仍可能解析目录内的链接，打开前后比对普通文件身份，非阻塞打开防止管道挂住请求。
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errCIFileChanged
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, before) || !info.Mode().IsRegular() {
		return nil, errCIFileChanged
	}
	const limit = 512 << 10
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return nil, errCIFileChanged
	}
	return data, nil
}

// ciFileAccess 保存一次 HTTP 操作开始时的项目目录身份。文件系统不受数据库事务保护，调用结束即丢弃。
type ciFileAccess struct {
	window  platformWindow
	project *Project
	dir     string
	info    os.FileInfo
}

// ciFileRequest 接收 w（http.ResponseWriter）和 r（*http.Request），返回工作树快照与可用标志。
// 在读取请求正文前固定目录，等待客户端期间发生目录改向时不得改写新的工作树，路径错误仅返回通用提示。
func (m *Module) ciFileRequest(w http.ResponseWriter, r *http.Request) (ciFileAccess, bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	window := m.platformWindow(r)
	p, dir, ok := m.project(w, r)
	if !ok {
		return ciFileAccess{}, false
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || !window.current(m, r) {
		writeErr(w, http.StatusConflict, errCIFileChanged)
		return ciFileAccess{}, false
	}
	return ciFileAccess{window: window, project: p, dir: dir, info: info}, true
}

// current 接收 m（*Module）、r（*http.Request）和 write（bool，是否修改本机文件）。
// 返回原绑定是否有效。单次读取项目，不跨文件访问持有事务。归档或缺少脚本权限时仅允许读取。
func (a ciFileAccess) current(m *Module, r *http.Request, write bool) bool {
	p, err := m.st.GetProject(a.project.ID)
	if err != nil || p.LocalDir != a.project.LocalDir || !p.UpdatedAt.Equal(a.project.UpdatedAt) ||
		write && (p.Archived || !m.scriptAccessAllowed()) {
		return false
	}
	info, err := os.Stat(a.dir)
	return err == nil && os.SameFile(info, a.info) && a.window.current(m, r)
}

// save 接收 m（*Module）、r（*http.Request）、name、content（string，已校验的文件名与正文）及
// create、overwrite（bool，是否允许新建或替换）。返回拒绝、目录漂移或写入错误。调用方持有项目操作资格。
// 先完整写入同目录临时文件。新建时用硬链接保证并发创建不会被覆盖，替换时用重命名避免改写原文件的其他硬链接。
func (a ciFileAccess) save(m *Module, r *http.Request, name, content string, create, overwrite bool) error {
	if validWorkflowFile(name) != nil || !a.current(m, r, true) {
		return errCIFileChanged
	}
	var createFor os.FileInfo
	if create {
		createFor = a.info
	}
	root, err := openCIDirectory(a.dir, createFor)
	if err != nil {
		return err
	}
	defer root.Close()
	before, err := root.Lstat(name)
	missing := errors.Is(err, os.ErrNotExist)
	mode := os.FileMode(0644)
	if missing {
		if !create {
			return os.ErrNotExist
		}
	} else if err != nil || !before.Mode().IsRegular() {
		return errCIFileChanged
	} else if !overwrite {
		return os.ErrExist
	} else if before.Mode().Perm()&0222 == 0 {
		return errCIFileChanged
	} else {
		mode = before.Mode().Perm()
	}
	tmp := ".dashbord-" + uuid.NewString()
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.WriteString(content)
	if err == nil {
		err = f.Chmod(mode)
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return errCIFileChanged
	}
	// 目录更名后旧句柄仍可写入，重新按工作树路径打开并比对身份。失败时只清理本次临时副本。
	current, err := openCIDirectory(a.dir, nil)
	if err != nil {
		return errCIFileChanged
	}
	defer current.Close()
	oldDir, oldErr := root.Stat(".")
	newDir, newErr := current.Stat(".")
	if oldErr != nil || newErr != nil || !os.SameFile(oldDir, newDir) || !a.current(m, r, true) {
		return errCIFileChanged
	}
	if missing {
		return root.Link(tmp, name)
	}
	now, err := root.Lstat(name)
	if err != nil || !os.SameFile(before, now) || before.Size() != now.Size() || !before.ModTime().Equal(now.ModTime()) || before.Mode() != now.Mode() {
		return errCIFileChanged
	}
	return root.Rename(tmp, name)
}
