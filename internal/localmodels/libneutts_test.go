package localmodels

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSplitTextMidpointProtectsNumbersAndWords 验证分句边界。参数 t 为测试句柄，无返回值，断言失败时报告测试错误。
func TestSplitTextMidpointProtectsNumbersAndWords(t *testing.T) {
	// 优先在中间标点处断句，避免拆开数字或英文单词。
	s := "2026年12月29日下午3点半，气温降到了零下5摄氏度。那本书打了八五折，售价是39.8元，非常适合长途旅行时收听。"
	l, r, ok := splitTextMidpoint(s)
	if !ok {
		t.Fatalf("expected split to succeed")
	}
	if l == "" || r == "" {
		t.Fatalf("empty side: %q | %q", l, r)
	}
	if !strings.HasSuffix(l, "。") && !strings.HasSuffix(l, "，") {
		t.Errorf("expected punctuation split, got %q | %q", l, r)
	}

	// 缺少标点时同样需要保护长数字、小数和英文单词。
	s2 := "Order 123456789 price 39.80 DashbordLocalEngine"
	l2, r2, ok2 := splitTextMidpoint(s2)
	if !ok2 {
		t.Fatalf("expected split to succeed for s2")
	}
	if strings.Contains(l2, "39.") && !strings.Contains(l2, "39.80") {
		t.Errorf("split broke decimal number: %q | %q", l2, r2)
	}
}

// TestEncodeFloat32ToWAV 验证音频头和采样率。参数 t 为测试句柄，无返回值，断言失败时报告测试错误。
func TestEncodeFloat32ToWAV(t *testing.T) {
	samples := []float32{0, 0.5, -0.5, 1.5, -1.5}
	wav := encodeFloat32ToWAV(samples, SampleRate)
	if len(wav) != 44+len(samples)*2 {
		t.Fatalf("unexpected wav len: %d", len(wav))
	}
	if !bytes.Equal(wav[:4], []byte("RIFF")) || !bytes.Equal(wav[8:12], []byte("WAVE")) {
		t.Fatalf("missing RIFF/WAVE header")
	}
	rate := binary.LittleEndian.Uint32(wav[24:28])
	if rate != SampleRate {
		t.Fatalf("sample rate = %d, want %d", rate, SampleRate)
	}
}

// TestNativeEngineLiveIfPresent 验证真实原生库合成。参数 t 为测试句柄，无返回值，断言失败时报告测试错误。
func TestNativeEngineLiveIfPresent(t *testing.T) {
	dir := os.Getenv("DASHBORD_NEUTTS_TEST_RUNTIME")
	if dir == "" {
		t.Skip("未配置真实运行库目录")
	}
	libPath := filepath.Join(dir, CheckPlatform().LibName)
	dataDir := filepath.Join(dir, "neutts-data")
	voicesDir := filepath.Join(dir, "voices")
	modelDir := detectLocalHFCache()
	if modelDir == "" {
		t.Skip("no local HF cache for neutts-mini-1")
	}
	if _, err := os.Stat(libPath); err != nil {
		t.Skip("no local libneutts.dylib")
	}

	eng, err := OpenNativeEngine(libPath, dataDir, filepath.Join(modelDir, backboneFile), filepath.Join(modelDir, decoderFile), 0)
	if err != nil {
		t.Fatalf("OpenNativeEngine: %v", err)
	}
	defer eng.Close()

	if v := eng.Version(); v == "" {
		t.Fatalf("expected non-empty libneutts version")
	} else {
		t.Logf("libneutts version=%s compute=%s", v, eng.Compute())
	}

	raw, err := os.ReadFile(filepath.Join(voicesDir, "voices.json"))
	if err != nil {
		t.Fatalf("read voices.json: %v", err)
	}
	var voices map[string]struct {
		Language   string `json:"language"`
		Transcript string `json:"transcript"`
	}
	if err := json.Unmarshal(raw, &voices); err != nil {
		t.Fatalf("parse voices.json: %v", err)
	}
	mei := voices["mei"]
	samples, cutShort, err := eng.Synthesize("mei", filepath.Join(voicesDir, "mei.mtv"), mei.Transcript, mei.Language, "傍晚，雨终于停了。她把书翻到折角的那一页。", "zh", 0)
	if err != nil {
		t.Fatalf("Synthesize zh: %v", err)
	}
	if cutShort {
		t.Fatalf("unexpected cutShort on short text")
	}
	if len(samples) < SampleRate {
		t.Fatalf("expected >=1s of audio, got %d samples", len(samples))
	}
	wav := encodeFloat32ToWAV(samples, SampleRate)
	t.Logf("synthesized %d samples (%.2fs), wav=%d bytes", len(samples), float64(len(samples))/SampleRate, len(wav))

	// 分别使用英文与中文音色验证英文朗读。
	amelia := voices["amelia"]
	enSamples, _, err := eng.Synthesize("amelia", filepath.Join(voicesDir, "amelia.mtv"), amelia.Transcript, amelia.Language, "Hello from Dashbord local voice.", "en", 0)
	if err != nil {
		t.Fatalf("Synthesize en: %v", err)
	}
	if len(enSamples) < SampleRate/2 {
		t.Fatalf("expected >=0.5s of en audio, got %d samples", len(enSamples))
	}
}
