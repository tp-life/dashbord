package remoteaccess

import (
	"encoding/json"
	"strings"

	wbsyncer "github.com/tp-life/workbench/syncer"
)

// PrefOrderRemoteAccess 指定远程访问偏好在全局 preferences 同步模块中的稳定排序位置。
const PrefOrderRemoteAccess = 130

const settingKeyRemoteAccessPrefs = "remote_access_prefs"

// TerminalPrefs 描述跨设备同步的快速终端全局默认偏好（单个档案的 preferences 可覆盖）。
type TerminalPrefs struct {
	FontFamily       string  `json:"fontFamily"`
	FontSize         int     `json:"fontSize"`
	LineHeight       float64 `json:"lineHeight"`
	Theme            string  `json:"theme"`
	CursorStyle      string  `json:"cursorStyle"`
	CopyOnSelect     bool    `json:"copyOnSelect"`
	RightClickPaste  bool    `json:"rightClickPaste"`
	Scrollback       int     `json:"scrollback"`
	KeepaliveSeconds int     `json:"keepaliveSeconds"`
	DefaultTmux      bool    `json:"defaultTmux"`
}

// DesktopPrefs 描述跨设备同步的远程桌面全局默认偏好（单个档案的 preferences 可覆盖）。
type DesktopPrefs struct {
	DefaultProtocol   string `json:"defaultProtocol"`
	Quality           string `json:"quality"`
	Resolution        string `json:"resolution"`
	ScaleMode         string `json:"scaleMode"`
	DefaultFullscreen bool   `json:"defaultFullscreen"`
	SoundEnabled      bool   `json:"soundEnabled"`
	ClipboardMode     string `json:"clipboardMode"`
	DefaultOpenMode   string `json:"defaultOpenMode"`
	TouchMode         string `json:"touchMode"`
}

// RemoteAccessPreferences 汇总远程访问的终端与桌面全局偏好（不含敏感凭据与本机路径）。
type RemoteAccessPreferences struct {
	Terminal TerminalPrefs `json:"terminal"`
	Desktop  DesktopPrefs  `json:"desktop"`
}

// DefaultRemoteAccessPreferences 返回远程访问全局偏好的出厂默认值。
func DefaultRemoteAccessPreferences() RemoteAccessPreferences {
	return RemoteAccessPreferences{
		Terminal: TerminalPrefs{
			FontFamily:       `"JetBrains Mono", "SF Mono", Menlo, monospace`,
			FontSize:         13,
			LineHeight:       1.25,
			Theme:            "auto",
			CursorStyle:      "block",
			CopyOnSelect:     true,
			RightClickPaste:  false,
			Scrollback:       5000,
			KeepaliveSeconds: 25,
			DefaultTmux:      false,
		},
		Desktop: DesktopPrefs{
			DefaultProtocol:   "auto",
			Quality:           "balanced",
			Resolution:        "auto",
			ScaleMode:         "fit",
			DefaultFullscreen: false,
			SoundEnabled:      true,
			ClipboardMode:     "manual",
			DefaultOpenMode:   "embedded",
			TouchMode:         "direct",
		},
	}
}

// Normalized 规范化偏好取值，限制字号、行高、滚屏行数及枚举值在安全范围内，确保多端序列化稳定。
func (p RemoteAccessPreferences) Normalized() RemoteAccessPreferences {
	def := DefaultRemoteAccessPreferences()
	out := p
	if strings.TrimSpace(out.Terminal.FontFamily) == "" {
		out.Terminal.FontFamily = def.Terminal.FontFamily
	}
	if out.Terminal.FontSize < 10 || out.Terminal.FontSize > 28 {
		out.Terminal.FontSize = def.Terminal.FontSize
	}
	if out.Terminal.LineHeight < 1.0 || out.Terminal.LineHeight > 2.0 {
		out.Terminal.LineHeight = def.Terminal.LineHeight
	}
	switch out.Terminal.Theme {
	case "auto", "dark", "light", "nord", "monokai":
	default:
		out.Terminal.Theme = def.Terminal.Theme
	}
	switch out.Terminal.CursorStyle {
	case "block", "underline", "bar":
	default:
		out.Terminal.CursorStyle = def.Terminal.CursorStyle
	}
	if out.Terminal.Scrollback < 500 || out.Terminal.Scrollback > 50000 {
		out.Terminal.Scrollback = def.Terminal.Scrollback
	}
	if out.Terminal.KeepaliveSeconds < 0 || out.Terminal.KeepaliveSeconds > 300 {
		out.Terminal.KeepaliveSeconds = def.Terminal.KeepaliveSeconds
	}

	switch out.Desktop.DefaultProtocol {
	case "auto", "rdp", "vnc":
	default:
		out.Desktop.DefaultProtocol = def.Desktop.DefaultProtocol
	}
	switch out.Desktop.Quality {
	case "smooth", "balanced", "hd":
	default:
		out.Desktop.Quality = def.Desktop.Quality
	}
	switch out.Desktop.Resolution {
	case "auto", "1280x800", "1920x1080", "2560x1440":
	default:
		out.Desktop.Resolution = def.Desktop.Resolution
	}
	switch out.Desktop.ScaleMode {
	case "fit", "original":
	default:
		out.Desktop.ScaleMode = def.Desktop.ScaleMode
	}
	switch out.Desktop.ClipboardMode {
	case "manual", "auto":
	default:
		out.Desktop.ClipboardMode = def.Desktop.ClipboardMode
	}
	switch out.Desktop.DefaultOpenMode {
	case "embedded", "native":
	default:
		out.Desktop.DefaultOpenMode = def.Desktop.DefaultOpenMode
	}
	switch out.Desktop.TouchMode {
	case "direct", "trackpad":
	default:
		out.Desktop.TouchMode = def.Desktop.TouchMode
	}
	return out
}

// PrefSpecs 实现 syncer.PrefProvider，使远程访问终端与桌面全局偏好自动随全局 preferences 模块同步。
func (m *Module) PrefSpecs() []wbsyncer.PrefEntitySpec { return m.st.PrefSpecs() }

// PrefSpecs 返回注册到共享 preferences 同步模块的 remote_access_prefs 条目。
// 仅在用户实际保存过偏好后才导出，避免空库产生无意义同步载荷；应用远端数据时不重发变更，严防回环。
func (s *Store) PrefSpecs() []wbsyncer.PrefEntitySpec {
	return []wbsyncer.PrefEntitySpec{{
		ID:    settingKeyRemoteAccessPrefs,
		Label: "远程访问偏好",
		Order: PrefOrderRemoteAccess,
		Export: func(_ wbsyncer.ExportOpts) (any, bool, error) {
			if s.wb == nil {
				return nil, false, nil
			}
			if ok, _ := s.wb.HasSetting(settingKeyRemoteAccessPrefs); !ok {
				return nil, false, nil
			}
			prefs, err := s.GetPreferences()
			if err != nil {
				return nil, false, err
			}
			return prefs.Normalized(), true, nil
		},
		Apply: func(raw json.RawMessage, _ wbsyncer.ApplyOpts) (bool, error) {
			prefs := DefaultRemoteAccessPreferences()
			if err := json.Unmarshal(raw, &prefs); err != nil {
				return false, err
			}
			if err := s.SyncSavePreferences(prefs); err != nil {
				return false, err
			}
			return true, nil
		},
	}}
}

// GetPreferences 读取当前全局远程访问偏好，未设置时返回规范默认值。
func (s *Store) GetPreferences() (RemoteAccessPreferences, error) {
	prefs := DefaultRemoteAccessPreferences()
	if s.wb == nil {
		return prefs, nil
	}
	raw, ok, err := s.wb.GetSetting(settingKeyRemoteAccessPrefs)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return prefs, err
	}
	if err := json.Unmarshal([]byte(raw), &prefs); err != nil {
		return DefaultRemoteAccessPreferences(), nil
	}
	return prefs.Normalized(), nil
}

// SavePreferences 保存本机用户修改的远程访问全局偏好，并自动记入全局 preferences 同步出站队列。
func (s *Store) SavePreferences(in RemoteAccessPreferences) (RemoteAccessPreferences, error) {
	norm := in.Normalized()
	raw, err := json.Marshal(norm)
	if err != nil {
		return norm, err
	}
	if s.wb != nil {
		if err := s.wb.PutPrefSetting(settingKeyRemoteAccessPrefs, string(raw), false); err != nil {
			return norm, err
		}
	}
	return norm, nil
}

// SyncSavePreferences 供同步引擎回放远端全局偏好时调用；严禁触发 RecordSyncChange 以防同步回环。
func (s *Store) SyncSavePreferences(in RemoteAccessPreferences) error {
	if s.wb == nil {
		return nil
	}
	norm := in.Normalized()
	raw, err := json.Marshal(norm)
	if err != nil {
		return err
	}
	return s.wb.SyncPutSetting(settingKeyRemoteAccessPrefs, string(raw))
}
