// 专注写作沿用笔记模块的便携偏好。每个选项各占一个同步实体，离线调字号不会覆盖另一端的行高。
// 当前窗格、光标、弹层与滚动位置只在浏览器会话内有意义，不写入偏好或备份。
package notes

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/tp-life/workbench/httpx"
)

const focusPrefix = "focus."

// 开关使用 0/1，行高用百分比保存，避免浮点误差造成相同设置在不同设备上的哈希不同。
var focusBounds = map[string][2]int{
	"width": {480, 1120}, "size": {14, 26}, "leading": {140, 240},
	"typewriter": {0, 1}, "paragraph": {0, 1}, "stats": {0, 1},
}

// validFocusValue 校验 key（string，去掉前缀的选项名）及 value（int，排版值或开关）。
// 返回 bool，未知键或越界值一律返回 false，无异常。
func validFocusValue(key string, value int) bool {
	bounds, ok := focusBounds[key]
	return ok && value >= bounds[0] && value <= bounds[1]
}

// handleFocusSettings 用 w（http.ResponseWriter）向 r（*http.Request）返回已经保存的专注选项。
// 无返回值。单次只读查询不需锁或事务，数据库失败返回 500，旧版不认识的值交给前端使用默认值。
func (m *Module) handleFocusSettings(w http.ResponseWriter, r *http.Request) {
	prefs, err := m.st.ListAllNotePrefs()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make(map[string]int)
	for _, p := range prefs {
		key, focus := strings.CutPrefix(p.Key, focusPrefix)
		if focus && p.Platform == "all" {
			if value, err := strconv.Atoi(p.ValueJSON); err == nil && validFocusValue(key, value) {
				out[key] = value
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// handleSaveFocusSetting 从 r（*http.Request）读取一个选项，经 w（http.ResponseWriter）返回结果。
// 无返回值。非法输入返回 400，写入失败返回 500。按键原子 UPSERT，无跨项读改写，不需要额外事务或锁。
// 重置同样写入明确的默认值，避免偏好缺失被旧设备解释成尚未同步。
func (m *Module) handleSaveFocusSetting(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Key   string `json:"key"`
		Value *int   `json:"value"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in) != nil || in.Value == nil || !validFocusValue(in.Key, *in.Value) {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("专注选项或取值无效"))
		return
	}
	if err := m.st.SetNotePref(focusPrefix+in.Key, "all", strconv.Itoa(*in.Value)); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("focus")
	httpx.WriteJSON(w, http.StatusOK, true)
}
