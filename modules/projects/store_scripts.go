// 项目自定义命令的规范化、凭据保护与持久化。
package projects

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"dashbord/modules/projects/domain/script"
	"github.com/google/uuid"
)

// ProjectScript 是项目内的自定义命令。旧数据缺少标识时按原项目和唯一名称确定身份，改名后仍沿用该标识。
type ProjectScript struct {
	ID      string   `json:"id,omitempty"`
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Dir     string   `json:"dir,omitempty"`    // 项目根目录内的相对子目录
	Pinned  bool     `json:"pinned,omitempty"` // 置顶到项目概览
	Env     []EnvVar `json:"env,omitempty"`    // 随同步凭据开关过滤的环境变量
}

// cleanScriptDir 接收 dir（子目录字符串），返回规范相对路径，绝对路径或越出项目时返回错误。
func cleanScriptDir(dir string) (string, error) {
	d := strings.TrimSpace(strings.ReplaceAll(dir, "\\", "/"))
	if d == "" || d == "." || d == "./" {
		return "", nil
	}
	if strings.HasPrefix(d, "/") {
		return "", fmt.Errorf("子目录必须为相对路径：%s", dir)
	}
	cleaned := path.Clean(d)
	if cleaned == "." {
		return "", nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("子目录不能超出项目根目录：%s", dir)
	}
	return cleaned, nil
}

// normalizeScriptEnv 接收 vars（环境变量列表），返回去掉空键并保留同名键最后值的副本，无错误。
func normalizeScriptEnv(vars []EnvVar) []EnvVar {
	if len(vars) == 0 {
		return nil
	}
	out := make([]EnvVar, 0, len(vars))
	seen := map[string]int{}
	for _, ev := range vars {
		k := strings.TrimSpace(ev.Key)
		if k == "" {
			continue
		}
		if idx, ok := seen[k]; ok {
			out[idx].Value = ev.Value
			continue
		}
		seen[k] = len(out)
		out = append(out, EnvVar{Key: k, Value: ev.Value})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// legacyScriptID 接收 project（项目标识）和 name（旧命令唯一名），返回可重复计算的标识，无错误。
// 旧库两端独立升级必须得到相同映射，不使用命令内容、目录、环境变量或数组下标作为身份。
func legacyScriptID(project, name string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("dashbord/projects/script/v1\x00"+project+"\x00"+strings.TrimSpace(name))).String()
}

// scriptIdentities 接收 list（脚本集合），返回用于领域判断的身份快照，无错误，避免业务判断接触命令和凭据。
func scriptIdentities(list []ProjectScript) []script.Identity {
	out := make([]script.Identity, len(list))
	for i, item := range list {
		out[i] = script.Identity{ID: item.ID, Name: item.Name}
	}
	return out
}

// identifyScripts 接收 project（所属项目）及 list（已解密的独立脚本副本），原地补齐历史身份并返回格式或重复错误。
// 只在内存投影旧数据。首次编辑后随原加密字段持久化，无需解密整库、改表或制造额外同步变更。
func identifyScripts(project string, list []ProjectScript) error {
	for i := range list {
		if list[i].ID == "" {
			list[i].ID = legacyScriptID(project, list[i].Name)
			continue
		}
		id, err := uuid.Parse(list[i].ID)
		if err != nil || id == uuid.Nil || id.String() != list[i].ID {
			return errors.New("项目自定义命令标识无效")
		}
	}
	return script.Validate(scriptIdentities(list))
}

// checkScriptCommands 接收 list（自定义命令），返回首个违规行号或空错误。
// 只显示序号。即使允许同步凭据，命令正文也会进入普通同步字段、执行历史和运行建议，不能承载秘密。
func checkScriptCommands(list []ProjectScript) error {
	for i, item := range list {
		if script.HasInlineCredential(item.Command) {
			return fmt.Errorf("第 %d 条自定义命令可能含明文凭据，请改用独立环境变量引用并检查历史备份、轮换已暴露的凭据", i+1)
		}
	}
	return nil
}

// scriptProjection 接收 project（项目标识）和 list（同步或恢复载荷），返回带身份的只读副本或校验错误。
// 旧记录没有标识，原文还承担清理凭据和快照校验。仅比较副本，避免改变其导出摘要。
func scriptProjection(project string, list []ProjectScript) ([]ProjectScript, error) {
	if err := checkScriptCommands(list); err != nil {
		return nil, err
	}
	out := append([]ProjectScript(nil), list...)
	if err := identifyScripts(project, out); err != nil {
		return nil, err
	}
	return out, nil
}

// 只在本进程存活。即使确认值流出也不能据此离线枚举变量值，重启后要求重新打开编辑器。
var scriptRevisionKey = []byte(rand.Text())

// scriptRevision 接收 id（项目标识）、dir（本机绑定目录）及 list（脚本快照），返回本机确认摘要或编码错误。
// 一并绑定环境变量和目录，防止打开窗口后使用别的命令配置。摘要不写入同步载荷、备份或日志。
func scriptRevision(id, dir string, list []ProjectScript) (string, error) {
	raw, err := json.Marshal([]any{id, dir, list})
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, scriptRevisionKey)
	mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// readScripts 接收 db（只读连接或写入事务）和 id（项目标识），返回稳定身份列表、本机绑定目录及读取、解密或校验错误。
// 脚本和目录来自同一行快照。无事务时只执行一次读取，保存时使用调用方的事务防止并发替换。
func (s *Store) readScripts(db projectSyncDB, id string) ([]ProjectScript, string, error) {
	var raw, dir string
	err := db.QueryRow("SELECT scripts_json,local_dir FROM projects_live_items WHERE id=?", id).Scan(&raw, &dir)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	out := []ProjectScript{}
	if err := s.unmarshalProtectedJSON(raw, &out); err != nil {
		return nil, "", err
	}
	if out == nil {
		out = []ProjectScript{}
	}
	if err := identifyScripts(id, out); err != nil {
		return nil, "", err
	}
	return out, dir, nil
}

// GetProjectScripts 按 id（项目标识）只读查询项目脚本，无需写锁。返回列表或读取、解密和身份错误。
func (s *Store) GetProjectScripts(id string) ([]ProjectScript, error) {
	list, _, err := s.readScripts(s.db, id)
	return list, err
}

var errScriptChanged = errors.New("命令或项目目录已变化，请重新读取后核对")

// SetProjectScripts 接收 id（项目标识）和 list（脚本列表），返回保存结果或校验、登记错误。
// 兼容既有内部整组写入。带版本的界面使用独立入口，避免把缺失标识的新命令认成已删除的旧命令。
func (s *Store) SetProjectScripts(id string, list []ProjectScript) ([]ProjectScript, error) {
	return s.saveProjectScripts(id, list, "")
}

// saveProjectScripts 接收 id（项目标识）、list（完整草稿）和 expected（预览摘要，空值仅供旧内部调用）。
// 返回已分配身份的列表或版本、校验、加密、写库与出站错误。校验当前版本和更新同处事务，提交后再登记。
func (s *Store) saveProjectScripts(id string, list []ProjectScript, expected string) ([]ProjectScript, error) {
	if err := s.beginProjectWrite(); err != nil {
		return nil, err
	}
	defer s.endProjectWrite()
	if list == nil && expected != "" {
		return nil, errors.New("缺少自定义命令列表")
	}
	clean := make([]ProjectScript, 0, len(list))
	seen := map[string]bool{}
	for _, sc := range list {
		sc.Name, sc.Command = strings.TrimSpace(sc.Name), strings.TrimSpace(sc.Command)
		if sc.Name == "" || sc.Command == "" {
			return nil, fmt.Errorf("命令的名称和内容都不能为空")
		}
		if seen[sc.Name] {
			return nil, fmt.Errorf("命令名称重复：%s", sc.Name)
		}
		if len(sc.Command) > 4000 {
			return nil, fmt.Errorf("命令过长：%s", sc.Name)
		}
		dir, err := cleanScriptDir(sc.Dir)
		if err != nil {
			return nil, err
		}
		sc.Dir = dir
		sc.Env = normalizeScriptEnv(sc.Env)
		seen[sc.Name] = true
		clean = append(clean, sc)
	}
	if err := checkScriptCommands(clean); err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	current, dir, err := s.readScripts(tx, id)
	if err != nil {
		return nil, err
	}
	if expected != "" {
		version, err := scriptRevision(id, dir, current)
		if err != nil {
			return nil, err
		}
		if version != expected {
			return nil, errScriptChanged
		}
	}
	ids, err := script.Assign(scriptIdentities(current), scriptIdentities(clean), expected == "")
	if err != nil {
		return nil, err
	}
	for i := range clean {
		clean[i].ID = ids[i]
		if clean[i].ID == "" {
			clean[i].ID = uuid.NewString()
		}
	}
	if err = identifyScripts(id, clean); err != nil {
		return nil, err
	}
	stored, err := s.marshalEncryptedJSON(clean)
	if err != nil {
		return nil, err
	}
	res, err := tx.Exec(`UPDATE projects_items SET scripts_json=?,updated_at=? WHERE id=? AND recycled_at IS NULL`, stored, time.Now().UTC(), id)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n != 1 {
		return nil, ErrNotFound
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	// 业务写入已提交。登记失败时明确告知本机已有内容，避免将其当成未保存而重复提交。
	if err := s.RecordSyncChange(SyncModProjects, "project", id, false); err != nil {
		return nil, errors.New("项目脚本已在本机保存，但同步登记失败，请刷新核对")
	}
	return clean, nil
}
