// 本机语音专项使用 macOS 自带中文音色和隔离缓存，只处理合成的统计计数，不播放声音或连接云服务。
package briefing

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/module"
)

// TestMarketLocalSpeech 接收 t（*testing.T），无返回值。验证授权计数进入本机合成、缓存、音频读取和撤权重建。
// 声音依赖设备已安装的音色，只在明确启用时执行，任何合成、权限或音频格式异常均失败。
func TestMarketLocalSpeech(t *testing.T) {
	if os.Getenv("MARKET_TEST_SPEECH") != "1" {
		t.Skip("按需运行系统语音验收")
	}
	dir := t.TempDir()
	key, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "briefing.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// 独立宿主没有并发读写，设置由仓储自行提交。只选择行情，避免读取用户日程等其他来源。
	if err = st.SaveBriefingPrefs(store.BriefingPrefs{Sections: []string{"market"}}); err != nil {
		t.Fatal(err)
	}
	enabled := true
	// 输入模块标识，返回当前开关。所有请求串行执行，不会在读取时并发变更授权。
	b := broker.New(func(string) bool { return enabled }, nil)
	// 接收上下文、调用身份和请求原文，返回隔离计数及取消错误。额外私密字段不能进入脚本。
	reply := func(ctx context.Context, _ broker.Caller, _ json.RawMessage) (any, error) {
		return map[string]any{"total": 5, "valid": 3, "up": 2, "down": 1, "text": "PRIVATE_TEST"}, ctx.Err()
	}
	if err = b.Provide("market-v2", module.CapabilitySpec{ID: "market-v2.briefing.v1", Visibility: "public", Effect: "read"}, reply); err != nil {
		t.Fatal(err)
	}
	m := New(st, nil, nil, b, nil, dir)
	calls := 0
	// 输入请求上下文、口播文本和云端音色，返回本机 WAV、接管标志及合成错误。
	// 只走标准输入和临时文件，限制为三十秒。失败禁止云端回退，防止隐私数据意外外发。
	m.LocalSpeak = func(ctx context.Context, script, _ string) ([]byte, bool, error) {
		calls++
		if strings.Contains(script, "PRIVATE_TEST") || strings.Contains(script, "上涨 2 项") != enabled {
			t.Fatal("语音内容越权或遗漏")
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		path := filepath.Join(dir, "speech.wav")
		cmd := exec.CommandContext(ctx, "/usr/bin/say", "-v", "Tingting", "--file-format=WAVE", "--data-format=LEI16@22050", "-o", path)
		cmd.Stdin = strings.NewReader(script)
		if err := cmd.Run(); err != nil {
			return nil, true, err
		}
		data, err := os.ReadFile(path)
		return data, true, err
	}
	const date = "2026-12-29"
	router := chi.NewRouter()
	m.Mount(router)
	for _, force := range []bool{true, false, true} {
		if calls == 1 && force {
			enabled = false
		}
		result, err := m.Generate(t.Context(), date, force)
		if err != nil || !result.HasAudio || result.AudioMime != "audio/wav" || strings.Contains(result.Script, "上涨 2 项") != enabled {
			t.Fatal("音频或计数错误", err)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/briefing/"+date+"/audio", nil))
		data := rec.Body.Bytes()
		if rec.Code != 200 || len(data) < 44000 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
			t.Fatal("音频读取失败", rec.Code, len(data))
		}
		t.Log("行情授权", enabled, "语音字节", len(data))
	}
	if calls != 2 || enabled {
		t.Fatal("缓存复用或撤权后重建异常")
	}
}
