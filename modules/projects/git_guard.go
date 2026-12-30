// Git 写入先占用项目，再按实际仓库公共目录串行。锁只存在本机进程中，不同步路径、等待队列或操作授权。
package projects

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// gitDirectoryIDs 接收 paths（按用途排序的规范目录路径），返回本机设备号和文件号序列或身份错误。
// 同一路径可以被另一份相同提交的克隆占用。只比较路径和提交无法保护原工作树的确认，目录时间则会被普通写入改变。
func gitDirectoryIDs(paths ...string) ([][2]uint64, error) {
	ids := make([][2]uint64, 0, len(paths))
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || workflowIdentity(info) == [2]uint64{} {
			return nil, errors.New("无法核对工作树目录身份，请刷新仓库")
		}
		ids = append(ids, workflowIdentity(info))
	}
	return ids, nil
}

// standardGitWorkspace 无参数，返回宿主是否使用当前目录对应的 Git 仓库和索引，无异常。
// 自定义目录可能使读取与随后写入落到不同工作树，不能用于本机预览和确认。
func standardGitWorkspace() bool {
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR"} {
		if _, exists := os.LookupEnv(key); exists {
			return false
		}
	}
	return true
}

// gitWriteScope 接收 ctx（限时上下文）、dir（项目绑定目录），返回规范工作树根与公共仓库路径。
// 目录别名应解析到同一把锁，绑定仓库子目录时不能让写操作波及上级仓库。
func gitWriteScope(ctx context.Context, dir string) (string, string, error) {
	if dir == "" {
		return "", "", errors.New("请先绑定本机仓库")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", "", errors.New("本机仓库目录不可用")
	}
	root, err := workspacePath(ctx, dir, "--show-toplevel")
	if err != nil || real != root {
		return "", "", errors.New("请确认本机目录指向工作树根目录")
	}
	common, err := workspacePath(ctx, dir, "--git-common-dir")
	if err != nil {
		return "", "", errors.New("无法核对仓库公共目录")
	}
	return root, common, nil
}

// lockGitWorkspace 接收 ctx（请求上下文）、p（已取得项目执行权的快照）及 wait（是否具备排队后重新预检的条件）。
// 返回释放函数或占用、取消、重绑错误。公共目录覆盖所有附属工作树，锁内不等待 Git、数据库或另一个请求。
func (m *Module) lockGitWorkspace(ctx context.Context, p *Project, wait bool) (func(), error) {
	if p.Archived || !standardGitWorkspace() {
		return nil, errors.New("请确认项目未归档且使用标准 Git 仓库与索引")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	dir := expandHome(p.LocalDir)
	root, common, err := gitWriteScope(ctx, dir)
	if err != nil {
		return nil, err
	}
	identity, err := gitDirectoryIDs(root, common)
	if err != nil {
		return nil, err
	}
	for {
		if ctx.Err() != nil {
			return nil, errors.New("获取仓库执行权已取消或超时，请刷新状态")
		}
		m.opMu.Lock()
		if m.workspaceBusy == nil {
			m.workspaceBusy = map[string]chan struct{}{}
		}
		prior := m.workspaceBusy[common]
		if prior != nil {
			m.opMu.Unlock()
			// 旧接口没有绑定执行前的完整快照，等待可能让原选择过期。仅允许能重新比对的命令等待。
			if !wait {
				return nil, errors.New("同一仓库的其他工作树正在执行操作，请稍后刷新")
			}
			select {
			case <-ctx.Done():
				return nil, errors.New("等待仓库执行权已取消或超时")
			case <-prior:
				continue
			}
		}
		done := make(chan struct{})
		m.workspaceBusy[common] = done
		m.opMu.Unlock()
		// 无参数释放函数只唤醒本次占用的等待者，无返回值。重复释放不会影响下一位执行者。
		release := func() {
			m.opMu.Lock()
			defer m.opMu.Unlock()
			if m.workspaceBusy[common] == done {
				delete(m.workspaceBusy, common)
				close(done)
			}
		}
		// 等待时项目、符号链接或工作树都可能被重新绑定。用短查询复核，不持有 SQLite 事务执行 Git。
		current, err := m.st.GetProject(p.ID)
		if err != nil || current.LocalDir != p.LocalDir || !current.UpdatedAt.Equal(p.UpdatedAt) || current.Archived != p.Archived {
			release()
			return nil, errBatchChanged
		}
		actual, shared, err := gitWriteScope(ctx, dir)
		after, identityErr := gitDirectoryIDs(actual, shared)
		if err != nil || root != actual || common != shared || identityErr != nil || !slices.Equal(identity, after) || ctx.Err() != nil {
			release()
			return nil, errors.New("仓库或工作树已变化，请重新预览")
		}
		return release, nil
	}
}

// acquireGitOperation 接收 w（响应流）、r（请求）、p（项目）和 op（操作名），返回按逆序释放的函数及成功标志。
// 失败时写入冲突提示并释放已取得的项目锁，不会占用后续回收或重试的执行权。
func (m *Module) acquireGitOperation(w http.ResponseWriter, r *http.Request, p *Project, op string) (func(), bool) {
	project, ok := m.acquireProjectOp(w, p, op)
	if !ok {
		return nil, false
	}
	release, err := m.lockGitWorkspace(r.Context(), p, op == "局部暂存")
	if err != nil {
		project()
		writeErr(w, http.StatusConflict, err)
		return nil, false
	}
	// 无参数、无返回值。先释放仓库，再释放项目，取消和命令失败也按相同次序退出。
	return func() { release(); project() }, true
}
