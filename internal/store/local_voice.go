// 本文件负责本机模型配置和可携带音色的持久化，两个键分开加密，跨设备只导出音色。
package store

import (
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

// LocalVoiceKey 是单例音色的设置键和同步实体标识，不能包含设备路径或令牌。
const LocalVoiceKey = "neutts_voice"

var voiceID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,64}$")

// GetLocalVoice 读取可携带音色，无参数。返回音色标识和解密或读取错误；空串表示尚无偏好。
// 单行读取依赖 SQLite 一致性快照，无需持有额外锁。
func (s *Store) GetLocalVoice() (string, error) {
	var voice string
	_, err := s.GetAppSettingJSON(LocalVoiceKey, &voice)
	return voice, err
}

// SyncSaveLocalVoice 应用远端音色。voice 为字符串标识，返回格式或单行写入错误。
// 远端应用沿用偏好适配器的冲突决策，单行覆盖无需额外事务，禁止再次投递到发件箱。
func (s *Store) SyncSaveLocalVoice(voice string) error {
	if !voiceID.MatchString(voice) {
		return errors.New("音色标识无效")
	}
	return s.SaveAppSettingJSON(LocalVoiceKey, voice)
}

// SaveLocalModelSettings 保存本机状态和可选音色。local 为可序列化配置，voice 为空表示不修改个人偏好。
// 返回标识、加密或数据库错误。版本指针与用户主动变更的音色须同时提交，避免磁盘写满时出现半次切换。
func (s *Store) SaveLocalModelSettings(local any, voice string) error {
	if voice == "" {
		return s.SaveAppSettingJSON("local_models", local)
	}
	if !voiceID.MatchString(voice) {
		return errors.New("音色标识无效")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for key, value := range map[string]any{"local_models": local, LocalVoiceKey: voice} {
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		enc := string(raw)
		if s.cipher != nil {
			enc, err = s.cipher.Encrypt(enc)
			if err != nil {
				return err
			}
		}
		if _, err = tx.Exec("INSERT INTO app_settings(key,value_enc,updated_at) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc,updated_at=excluded.updated_at", key, enc, time.Now().UTC()); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPreferences, "pref", LocalVoiceKey, false)
	return nil
}
