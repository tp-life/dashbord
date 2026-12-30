// 项目运行配置的设备适配器。只在本机解析变量，密文、工作树路径、临时输入及审批均排除在同步和便携备份之外。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dashbord/modules/hostkit/sealjson"
	"dashbord/modules/projects/domain/script"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// profileRuntime 是单次请求的本机选择。Root 只在服务端已核对的工作树集合中匹配，不作为任意文件系统路径使用。
type profileRuntime struct {
	Base      string            `json:"base,omitempty"`
	Root      string            `json:"root,omitempty"`
	Temporary map[string]string `json:"temporary,omitempty"`
}

// profileLocation 持有工作树身份、端口和编辑器候选。独立目录没有 Git 提交，也只能选项目当前绑定。
type profileLocation struct {
	Tree    taskTree   `json:"tree"`
	Choices []taskTree `json:"choices"`
	Port    int        `json:"port"`
	scope   string
	binding profileBinding
}

// profileBinding 只在本机请求及执行计划中保留。持久密文沿用物理工作树键，
// 编辑与运行还要核对仓库登记，防止原路径被另一份同提交的仓库占用后沿用旧批准。
type profileBinding struct {
	paths  []string
	digest string
}

// current 无参数，返回原目录及仓库登记是否仍有效。锁内只查文件身份，不运行 Git 或读取用户文件。
// 普通目录变成仓库时也要重新预览，避免跳过分支和提交检查。路径丢失或无法读取均视为失效。
func (b profileBinding) current() bool {
	if len(b.paths) == 0 {
		return false
	}
	if len(b.paths) == 1 {
		if _, err := os.Lstat(filepath.Join(b.paths[0], ".git")); !os.IsNotExist(err) {
			return false
		}
	}
	ids, err := gitDirectoryIDs(b.paths...)
	if err != nil {
		return false
	}
	digest, err := partialDigest(b.paths, ids)
	return err == nil && b.digest == digest
}

// resolveProfileLocation 接收 ctx（时限）、p（当前项目）、selected（目标工作树，可空），返回核实后的目录与身份或错误。
// 只有仓库清单确认且反向链接正确的工作树才能使用。目录重建后即使路径相同也不会沿用旧树的凭据。
func resolveProfileLocation(ctx context.Context, p *Project, selected string) (profileLocation, error) {
	var out profileLocation
	root, err := environmentRoot(expandHome(p.LocalDir))
	if err != nil || p.Archived {
		return out, errors.New("请先绑定可用项目目录并解除归档")
	}
	if selected == "" {
		selected = root
	}
	if _, err := os.Lstat(filepath.Join(root, ".git")); os.IsNotExist(err) {
		if selected != root {
			return out, errScriptChanged
		}
		out.Tree = taskTree{Path: root}
		out.Choices = []taskTree{out.Tree}
		out.binding.paths = []string{root}
	} else {
		if !standardGitWorkspace() {
			return out, errors.New("请清除宿主的 Git 目录或索引覆盖")
		}
		ws, err := readProjectTrees(ctx, p)
		if err != nil {
			// 尚无首个提交时没有可切换的版本，只允许已绑定根目录。其他 Git 失败不能退化为普通目录。
			if selected != root || ws.Base.Root != root || ws.Base.Head == "" || strings.Trim(ws.Base.Head, "0") != "" {
				return out, errors.New("无法核对项目工作树，请检查仓库登记")
			}
			ws.Trees = []taskTree{{Path: root, Branch: ws.Base.Branch, Head: ws.Base.Head}}
		}
		out.Choices = ws.Trees
		for _, tree := range ws.Trees {
			if tree.Path != selected {
				continue
			}
			meta, err := treeMeta(ctx, ws, tree)
			if err != nil {
				return out, err
			}
			out.Port, err = readTreePort(meta)
			if err != nil {
				return out, err
			}
			out.Tree = tree
			out.binding.paths = []string{tree.Path, root, ws.Base.Common, meta}
			break
		}
		if out.Tree.Path == "" {
			return out, errors.New("选定工作树已移除或不属于此项目")
		}
	}
	ids, err := gitDirectoryIDs(out.binding.paths...)
	if err != nil {
		return out, errScriptChanged
	}
	out.binding.digest, err = partialDigest(out.binding.paths, ids)
	if err != nil {
		return out, err
	}
	out.scope, err = partialDigest("worktree", out.Tree.Path, ids[0])
	return out, err
}

// profileSecrets 将密文与项目、配置、范围和版本绑定。移动错误列、密钥缺席或解密失败时拒绝启动，不能静默回退。
type profileSecrets struct {
	Project, Profile, Scope, Revision string
	Values                            map[string]string
}

// profileLocalValues 一次性读出两个层级。设备默认可跨同项目的工作树，另一个范围仅属于当前物理目录。
type profileLocalValues struct {
	Device, Tree profileSecrets
}

// loadProfileInputs 接收 db（只读连接或事务）、project、id（稳定身份）、scope（工作树键），返回同一快照内的两层或读取错误。
// 一条 SELECT 读取两个范围，不加写锁。没有密钥时仅允许没有保存记录的旧配置，永远不接收明文降级。
func (s *Store) loadProfileInputs(db projectRows, project, id, scope string) (profileLocalValues, error) {
	values := profileLocalValues{Device: profileSecrets{Project: project, Profile: id, Scope: "device", Values: map[string]string{}}, Tree: profileSecrets{Project: project, Profile: id, Scope: scope, Values: map[string]string{}}}
	rows, err := db.Query("SELECT scope,revision,sealed FROM projects_profile_inputs WHERE project_id=? AND profile_id=? AND scope IN ('device',?)", project, id, scope)
	if err != nil {
		return values, err
	}
	defer rows.Close()
	for rows.Next() {
		var key, version, raw string
		if err := rows.Scan(&key, &version, &raw); err != nil {
			return values, err
		}
		var entry profileSecrets
		if s.wb == nil || s.wb.Cipher() == nil || !strings.HasPrefix(raw, sealjson.Prefix) || !sealjson.UnmarshalChecked(s.wb.Cipher(), raw, &entry) || entry.Project != project || entry.Profile != id || entry.Scope != key || entry.Revision != version || entry.Values == nil {
			return values, errors.New("本机变量无法解密或归属已变化")
		}
		if key == "device" {
			values.Device = entry
		} else {
			values.Tree = entry
		}
	}
	return values, rows.Err()
}

// stamp 按 version（便携定义版本）、where（已核实的工作树）生成不含变量内容的编辑基线，返回摘要或编码错误。
func (v profileLocalValues) stamp(version string, where profileLocation) (string, error) {
	return partialDigest(v.Device.Project, v.Device.Profile, version, where.Tree, where.binding.digest, where.Port, v.Tree.Scope, v.Device.Revision, v.Tree.Revision)
}

// patchProfileLayer 接收 tx（本机写事务）、def（当前定义）、entry（已核对的本层值）、changes（空指针删除，空字符串显式覆盖）。
// 返回校验、加密或写入错误。两层共享外部事务，任意失败全部回滚。删除最后一项仍更新版本，避免旧窗口覆盖新决定。
func (s *Store) patchProfileLayer(tx *sql.Tx, def script.Profile, entry profileSecrets, changes map[string]*string) error {
	if len(changes) == 0 {
		return nil
	}
	if s.wb == nil || s.wb.Cipher() == nil {
		return errors.New("本机没有可用密钥，不能保存覆盖值")
	}
	for key, value := range changes {
		if value == nil {
			if err := def.ValidateInput(key, "", true); err != nil {
				return err
			}
			delete(entry.Values, key)
			continue
		}
		if err := def.ValidateInput(key, *value, false); err != nil {
			return err
		}
		entry.Values[key] = *value
	}
	if len(entry.Values) > 128 {
		return errors.New("本机覆盖过多，请先移除不再使用的变量")
	}
	entry.Revision = uuid.NewString()
	sealed, err := sealjson.Marshal(s.wb.Cipher(), entry)
	if err != nil {
		return errors.New("本机变量加密失败")
	}
	_, err = tx.Exec(`INSERT INTO projects_profile_inputs(project_id,profile_id,scope,revision,sealed) VALUES(?,?,?,?,?)
 ON CONFLICT(project_id,profile_id,scope) DO UPDATE SET revision=excluded.revision,sealed=excluded.sealed`, entry.Project, entry.Profile, entry.Scope, entry.Revision, sealed)
	return err
}

// profileInputRequest 只在明确写入时提交改动键。载荷不可写入日志、错误、同步或审批历史。
type profileInputRequest struct {
	ID      string             `json:"id"`
	Version string             `json:"version"`
	Root    string             `json:"root"`
	Base    string             `json:"base"`
	Device  map[string]*string `json:"device"`
	Tree    map[string]*string `json:"tree"`
}

// saveProfileInputs 接收 p（项目）、where（已核实目录）、in（本机补丁），返回冲突或保存错误。
// 项目可见性、版本头和两个层级的编辑基线在同一事务重新核对。密文绑定本机密钥，不写出站或便携项目时间戳。
func (s *Store) saveProfileInputs(p *Project, where profileLocation, in profileInputRequest) error {
	if err := s.beginProjectWrite(); err != nil {
		return err
	}
	defer s.endProjectWrite()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var dir string
	if err := tx.QueryRow("SELECT local_dir FROM projects_live_items WHERE id=? AND archived=0", p.ID).Scan(&dir); err != nil || dir != p.LocalDir {
		return errScriptChanged
	}
	def, err := profileAtVersion(tx, p.ID, in.ID, in.Version)
	if err != nil || def.Kind != "task" {
		return errScriptChanged
	}
	local, err := s.loadProfileInputs(tx, p.ID, in.ID, where.scope)
	if err != nil {
		return err
	}
	base, err := local.stamp(in.Version, where)
	if err != nil || base != in.Base || !where.binding.current() {
		return errors.New("本机变量或工作树已变化，请重新读取")
	}
	if err := s.patchProfileLayer(tx, *def, local.Device, in.Device); err != nil {
		return err
	}
	if err := s.patchProfileLayer(tx, *def, local.Tree, in.Tree); err != nil {
		return err
	}
	return tx.Commit()
}

// profileAtVersion 接收 db（连接或事务）、project、id、version（配置范围），返回唯一且有效的当前配置或拒绝错误。
// 先读取全部分支再检查父关系，任何新分支、删除或移除决定都使之前的选择无效。
func profileAtVersion(db projectRows, project, id, version string) (*script.Profile, error) {
	if id == "" || version == "" {
		return nil, errScriptChanged
	}
	rows, err := readRunProfiles(db, project, id)
	if err != nil {
		return nil, err
	}
	if slices.Equal(script.Heads(rows), []string{version}) {
		for _, v := range rows {
			if v.ID() == version && v.Definition != nil {
				return v.Definition, nil
			}
		}
	}
	return nil, errScriptChanged
}

// handleProfileInputs 接收 w（响应）和 r（输入查询或显式修改），无返回值。只回传名称、是否为空及来源，禁止回显密文或实际值。
// 读写与执行共享宿主脚本权限。请求只允许项目当前配置，保存后发布刷新事件，不触发任何进程。
func (m *Module) handleProfileInputs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in profileInputRequest
	if !decode(w, r, &in) {
		return
	}
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, 404, ErrNotFound)
		return
	}
	def, err := profileAtVersion(m.st.db, p.ID, in.ID, in.Version)
	if err != nil || def.Kind != "task" {
		writeErr(w, 409, errScriptChanged)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	where, err := resolveProfileLocation(ctx, p, in.Root)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if len(in.Device)+len(in.Tree) > 0 {
		m.opMu.Lock()
		err = m.st.saveProfileInputs(p, where, in)
		m.opMu.Unlock()
		if err != nil {
			writeErr(w, 409, err)
			return
		}
		m.changed("本机运行变量已更新")
	}
	local, err := m.st.loadProfileInputs(m.st.db, p.ID, in.ID, where.scope)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	base, err := local.stamp(in.Version, where)
	if err != nil {
		writeErr(w, 409, errScriptChanged)
		return
	}
	_, sources, err := resolveProfileVariables(p, *def, local, nil, where.Port, false)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	unused := map[string][]string{}
	for layer, entry := range map[string]profileSecrets{"device": local.Device, "tree": local.Tree} {
		for key := range entry.Values {
			if !slices.Contains(def.Env, key) {
				unused[layer] = append(unused[layer], key)
			}
		}
		slices.Sort(unused[layer])
	}
	writeJSON(w, 200, map[string]any{"location": where, "base": base, "variables": sources, "unused": unused})
}
