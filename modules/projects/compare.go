// 项目比较只读取已跟踪的差异。清单及详情按用户给定的方向生成，不写索引、工作树、项目库或同步队列。
package projects

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"dashbord/modules/projects/domain/repository"
)

// compareRequest 的文件选择必须携带同一轮清单的版本。允许加载大文件只对当前文件和版本生效。
type compareRequest struct {
	// 仅由服务端现场取证，客户端不能指定本次清单所属的仓库。
	workspace string
	UpdatedAt time.Time             `json:"updated_at"`
	Base      repository.CompareEnd `json:"base"`
	Target    repository.CompareEnd `json:"target"`
	Path      string                `json:"path,omitempty"`
	Version   string                `json:"version,omitempty"`
	Large     bool                  `json:"large,omitempty"`
}

// compareItem 以当前方向表示单个已跟踪的路径。工作树没有固化对象号，改用本机文件状态作为二次读取基线。
type compareItem struct {
	Path   string        `json:"path"`
	Status string        `json:"status"`
	Left   compareObject `json:"left"`
	Right  compareObject `json:"right"`
}

// compareView 首次返回轻量清单，选择文件后只返回该文件的详情。完整提交号独立于前端标签，供用户核对基准。
type compareView struct {
	Workspace string         `json:"workspace"`
	Base      string         `json:"base"`
	Target    string         `json:"target"`
	Version   string         `json:"version"`
	Items     []compareItem  `json:"items,omitempty"`
	Detail    *compareDetail `json:"detail,omitempty"`
	Limit     int            `json:"limit"`
	Maximum   int            `json:"maximum"`
}

var errCompareChanged = errors.New("比较来源或文件发生变化，请重新比较")

// resolveCompareEnd 接收 ctx（限时请求）、root（根目录）、end（已校验来源），返回完整提交号或可变来源标识。
// 精确查找分支和标签，显式剥离附注标签。拒绝把不存在的标识、树、文件或其他对象猜作分支。
func resolveCompareEnd(ctx context.Context, root string, end repository.CompareEnd) (string, error) {
	if end.Kind == "worktree" || end.Kind == "index" {
		return end.Kind, nil
	}
	ref := end.Ref
	if end.Kind != "commit" {
		out, err := sourceGit(ctx, root, "show-ref", "--verify", "--hash", "--", ref)
		if err != nil {
			return "", errors.New("指定的分支或标签已不存在")
		}
		ref = strings.TrimSpace(string(out))
		if validSHA(ref) != nil {
			return "", errCompareChanged
		}
	}
	raw, err := sourceGit(ctx, root, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	id := strings.TrimSpace(string(raw))
	if err != nil || validSHA(id) != nil || (len(id) != 40 && len(id) != 64) || end.Kind == "commit" && ref != "HEAD" && id != ref {
		return "", errors.New("无法解析提交，请核对完整提交号或引用")
	}
	return id, nil
}

// compareInventory 接收 ctx、root（限时本机读取）、p（项目快照）和 in（比较方向），返回清单与基线摘要或错误。
// 只要求 Git 给出对象、模式和路径。关闭重命名推断以免清单阶段打开所有大文件，改名按旧路径删除、新路径新增展示。
func compareInventory(ctx context.Context, root string, p *Project, in compareRequest) (compareView, error) {
	v := compareView{Workspace: in.workspace, Limit: sourceLimit, Maximum: sourceMaximum}
	reverse, err := repository.CompareDirection(in.Base, in.Target)
	if err != nil {
		return v, err
	}
	if v.Base, err = resolveCompareEnd(ctx, root, in.Base); err != nil {
		return v, err
	}
	if v.Target, err = resolveCompareEnd(ctx, root, in.Target); err != nil {
		return v, err
	}
	a, b := v.Base, v.Target
	if reverse {
		a, b = b, a
	}
	args := []string{"diff", "--raw", "-z", "--no-abbrev", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=dirty"}
	if b == "index" {
		args = append(args, "--cached")
	}
	if a != "index" {
		args = append(args, a)
	}
	if b != "index" && b != "worktree" {
		args = append(args, b)
	}
	raw, err := sourceGit(ctx, root, append(args, "--")...)
	if err != nil {
		return v, err
	}
	v.Items, err = compareRows(ctx, root, raw, b == "worktree", reverse)
	if err != nil {
		return v, err
	}
	// 两个比较方向都绑定工作树一侧的身份和状态变更时间。服务端摘要覆盖原地保存与同名替换，
	// 设备号、文件号和状态变更时间不进入浏览器可见的清单，也不影响两个 Git 对象之间的比较。
	var files []compareFileState
	if b == "worktree" {
		files = make([]compareFileState, len(v.Items))
		for i, item := range v.Items {
			files[i] = item.Right.local
			if reverse {
				files[i] = item.Left.local
			}
		}
	}
	v.Version, err = partialDigest(p.ID, p.UpdatedAt, root, v.Workspace, in.Base, in.Target, v.Base, v.Target, v.Items, files)
	return v, err
}

// compareRows 输入 ctx（请求期限）、root（工作树）、raw（零字节分隔的原始差异）、working（右侧是否工作树）和 reverse（是否交换）。
// 返回按用户方向排列的条目或格式错误。冲突可能在同一路径产生多条记录，只保留一个不可当普通文件读取的冲突标记。
func compareRows(ctx context.Context, root string, raw []byte, working, reverse bool) ([]compareItem, error) {
	items := []compareItem{}
	seen := map[string]int{}
	for len(raw) > 0 {
		// 比较工作树会逐路径读取文件属性。切换方向后不再为失效清单继续遍历磁盘。
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line, tail, ok := bytes.Cut(raw, []byte{0})
		if !ok || len(line) == 0 || line[0] != ':' {
			return nil, errCompareChanged
		}
		path, rest, ok := bytes.Cut(tail, []byte{0})
		raw = rest
		name := string(path)
		fields := strings.Fields(string(line[1:]))
		if !ok || len(fields) != 5 || name == "" || repository.CheckSourcePath(name) != nil || validSHA(fields[2]) != nil || validSHA(fields[3]) != nil {
			return nil, errors.New("比较清单含无法安全展示的路径或对象，请在本机核对")
		}
		if index, exists := seen[name]; exists {
			items[index].Status = "U"
			continue
		}
		if len(items) >= 20000 {
			return nil, errors.New("变更超过 20000 项，请缩小比较范围或在本机查看")
		}
		item := compareItem{Path: name, Status: fields[4], Left: compareObject{Mode: fields[0], Object: fields[2]}, Right: compareObject{Mode: fields[1], Object: fields[3]}}
		if working && item.Right.regular() && item.Status != "U" {
			// 工作树的原始差异可能包含全零对象号，不能把它传给 cat-file，也不能沿工作树符号链接读取。
			item.Right.Object = ""
			info, err := compareStat(root, name)
			if err != nil {
				return nil, err
			}
			item.Right.local = compareState(info)
			if item.Right.local.ID == [2]uint64{} {
				return nil, errCompareChanged
			}
			item.Right.Size, item.Right.Modified = item.Right.local.Size, item.Right.local.Modified
		}
		if reverse {
			item.Left, item.Right = item.Right, item.Left
			switch item.Status {
			case "A":
				item.Status = "D"
			case "D":
				item.Status = "A"
			}
		}
		seen[name] = len(items)
		items = append(items, item)
	}
	return items, nil
}

// handleCompare 接收 w（响应）及 r（只读比较请求），无返回值。项目、来源或清单漂移时须重新选取，禁止拼接不同时间的结果。
// 只短暂读取项目快照，无数据库写锁或跨 Git 的长事务。文件详情读取后再次核对可变来源，避免在途切换分支造成错位。
func (m *Module) handleCompare(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !m.requireSource(w, false) {
		return
	}
	var in compareRequest
	if !decode(w, r, &in) {
		return
	}
	if _, err := repository.CompareDirection(in.Base, in.Target); err != nil {
		writeErr(w, 400, err)
		return
	}
	if repository.CheckSourcePath(in.Path) != nil || (in.Path == "") != (in.Version == "") || in.Large && in.Path == "" {
		writeErr(w, 400, errors.New("请从当前比较清单选择文件"))
		return
	}
	p, _, ok := m.project(w, r)
	if !ok {
		return
	}
	if !p.UpdatedAt.Equal(in.UpdatedAt) {
		writeErr(w, 409, errCompareChanged)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithValue(r.Context(), isolatedGitRead{}, true), readTimeout)
	defer cancel()
	root, scope, err := sourceWorkspace(ctx, p)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	in.workspace = scope
	v, err := compareInventory(ctx, root, p, in)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if in.Path != "" {
		if in.Version != v.Version {
			writeErr(w, 409, errCompareChanged)
			return
		}
		for _, item := range v.Items {
			if item.Path == in.Path {
				v.Detail, err = readCompareDetail(ctx, root, item, in.Large)
				break
			}
		}
		if err != nil {
			writeErr(w, 409, err)
			return
		}
		if v.Detail == nil {
			writeErr(w, 409, errCompareChanged)
			return
		}
		v.Items = nil
		current, e := compareInventory(ctx, root, p, in)
		if e != nil || current.Version != v.Version {
			writeErr(w, 409, errCompareChanged)
			return
		}
	}
	if !m.sourceCurrent(ctx, p.ID, scope, "") {
		writeErr(w, 409, errCompareChanged)
		return
	}
	if !m.requireSource(w, false) {
		return
	}
	writeJSON(w, 200, v)
}
