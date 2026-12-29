// 编辑会话的短期草稿授权与按平台同步的快捷键偏好。密钥仅保留在本机活动会话，不进入偏好、同步或备份。
package notes

import (
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/httpx"
)

// handleDraftKey 根据 r（*http.Request）的当前页解锁凭据向 w（http.ResponseWriter）返回独立草稿子密钥。
// 无返回值。拒绝失效会话和非锁定页，数据库错误或派生失败按错误状态响应，不接受降级为明文草稿。
func (m *Module) handleDraftKey(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := chi.URLParam(r, "id")
	n, err := m.st.GetNote(id)
	if err != nil || !n.Locked || n.DeletedAt != nil {
		writeLockErr(w, errLocked)
		return
	}
	// 用当前数据库密文核验会话，另一端刚修改过密码时不能再派生旧密钥。派生范围限定到单篇，
	// 即使父子笔记共用密码，客户端仍不能用某篇的草稿密钥解密其他页面或正式笔记。
	_, key, err := m.noteContent(r, n)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	child, err := hkdf.Key(sha256.New, key, nil, "dashbord/notes/local-draft/v1/"+id, 32)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string][]byte{"key": child})
}

const shortcutPrefKey = "editor.shortcuts"

var shortcutPattern = regexp.MustCompile(`^Mod(\+Alt)?(\+Shift)?\+([A-Z0-9]|/)$`)
var shortcutDefaults = map[string]string{"save": "Mod+S", "search": "Mod+Shift+F", "find": "Mod+F", "replace": "Mod+Alt+F", "create": "Mod+Alt+N", "today": "Mod+Alt+D", "help": "Mod+/"}

// validateShortcuts 校验 keys（map[string]string，单平台的完整快捷键映射），返回错误或 nil。
// 允许空映射显式恢复默认。禁止同键多义以及覆盖宿主、输入法和编辑器已有的固定命令。
func validateShortcuts(keys map[string]string) error {
	if keys == nil || len(keys) > 0 && len(keys) != len(shortcutDefaults) {
		return errors.New("请提交完整的快捷键映射")
	}
	taken := map[string]bool{"Mod+J": true, "Mod+K": true, "Mod+Shift+D": true, "Mod+Shift+E": true, "Mod+Shift+K": true, "Mod+Shift+S": true}
	for _, c := range "ABCEIUVXYZ" {
		taken["Mod+"+string(c)] = true
	}
	for _, c := range "0123" {
		taken["Mod+Alt+"+string(c)] = true
	}
	for k, v := range keys {
		if shortcutDefaults[k] == "" || !shortcutPattern.MatchString(v) || taken[v] {
			return errors.New("快捷键无效或存在冲突，请重新录入")
		}
		taken[v] = true
	}
	return nil
}

// handleEditorShortcuts 使用 r（*http.Request）读写当前平台的完整映射，经 w（http.ResponseWriter）返回结果。
// 无返回值。非法输入返回 400，读写失败返回 500。单行原子 UPSERT 避免并发合并导致同一按键触发多个命令。
// 各平台分别使用现有 note_pref 自然键，恢复默认同样投递同步记录，不产生额外数据库表。
func (m *Module) handleEditorShortcuts(w http.ResponseWriter, r *http.Request) {
	platform := r.URL.Query().Get("platform")
	if platform != "mac" && platform != "linux" && platform != "windows" {
		httpx.WriteErr(w, 400, errors.New("未知快捷键平台"))
		return
	}
	keys := map[string]string{}
	if r.Method == http.MethodPut {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&keys); err != nil {
			httpx.WriteErr(w, 400, err)
			return
		}
		if err := validateShortcuts(keys); err != nil {
			httpx.WriteErr(w, 400, err)
			return
		}
		raw, _ := json.Marshal(keys)
		if err := m.st.SetNotePref(shortcutPrefKey, platform, string(raw)); err != nil {
			httpx.WriteErr(w, 500, err)
			return
		}
		m.changed("shortcuts")
	} else {
		p, err := m.st.GetNotePref(shortcutPrefKey, platform)
		if err != nil && !errors.Is(err, ErrNotFound) {
			httpx.WriteErr(w, 500, err)
			return
		}
		if p != nil && (json.Unmarshal([]byte(p.ValueJSON), &keys) != nil || validateShortcuts(keys) != nil) {
			keys = map[string]string{}
		}
	}
	if len(keys) == 0 {
		keys = shortcutDefaults
	}
	httpx.WriteJSON(w, 200, keys)
}
