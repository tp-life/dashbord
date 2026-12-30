// 语音适配器只使用宿主已有的识别设置。禁止将原件写入临时目录，禁止回退到对话模型或自动重新发送。
package infrastructure

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/tp-life/workbench/ai"
)

// HostSpeech 借用宿主服务读取设置和解析代理，不持久保存采样或密钥。
type HostSpeech struct{ Service *ai.Service }

// configuration 无参数，返回语音配置、脱敏展示路由和配置错误。指纹只留在进程内，密钥、路径或代理策略变化都会使旧授权失效。
func (h HostSpeech) configuration() (ai.Settings, application.TutorRoute, error) {
	var route application.TutorRoute
	if h.Service == nil {
		return ai.Settings{}, route, ai.ErrASRNotConfigured
	}
	cfg, err := h.Service.Settings()
	if err != nil || !cfg.ASRConfigured() {
		return ai.Settings{}, route, ai.ErrASRNotConfigured
	}
	u, err := url.Parse(cfg.ASRBaseURL)
	if err != nil || u.Hostname() == "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return ai.Settings{}, route, errors.New("请检查语音服务地址，不能包含登录信息、查询参数或片段")
	}
	raw, err := json.Marshal([]any{cfg.ASRBaseURL, cfg.ASRModel, cfg.ASRKey(), cfg.ViaProxy})
	if err != nil {
		return ai.Settings{}, route, err
	}
	route = application.TutorRoute{Provider: "asr", Model: cfg.ASRModel, Site: u.Scheme + "://" + u.Host, Proxy: cfg.ViaProxy, Fingerprint: sha256.Sum256(raw)}
	return cfg, route, nil
}

// Destination 无参数，返回本次可用的语音服务或配置错误，预览时不会连接模型。
func (h HostSpeech) Destination() (application.TutorRoute, error) {
	_, route, err := h.configuration()
	return route, err
}

// speechBody 接收已核验的单声道采样、模型和语种，返回表单及媒体类型或编码错误。
// 从零生成固定的四十四字节文件头，保证提供方不会收到原件文件名、作者、章节、封面或其他数据轨。
func speechBody(samples []byte, model, lang string) (*bytes.Buffer, string, error) {
	buf := new(bytes.Buffer)
	m := multipart.NewWriter(buf)
	for _, field := range [][2]string{{"model", model}, {"response_format", "verbose_json"}, {"timestamp_granularities[]", "segment"}, {"language", lang}} {
		if field[1] != "" {
			if err := m.WriteField(field[0], field[1]); err != nil {
				return nil, "", err
			}
		}
	}
	w, err := m.CreateFormFile("file", "clip.wav")
	if err != nil {
		return nil, "", err
	}
	var wav [44]byte
	copy(wav[:], "RIFF")
	copy(wav[8:], "WAVEfmt ")
	copy(wav[36:], "data")
	order := binary.LittleEndian
	order.PutUint32(wav[4:], uint32(len(samples)+36))
	order.PutUint32(wav[16:], 16)
	order.PutUint16(wav[20:], 1)
	order.PutUint16(wav[22:], 1)
	order.PutUint32(wav[24:], 16000)
	order.PutUint32(wav[28:], 32000)
	order.PutUint16(wav[32:], 2)
	order.PutUint16(wav[34:], 16)
	order.PutUint32(wav[40:], uint32(len(samples)))
	if _, err = w.Write(wav[:]); err != nil {
		return nil, "", err
	}
	if _, err = w.Write(samples); err != nil {
		return nil, "", err
	}
	if err = m.Close(); err != nil {
		return nil, "", err
	}
	return buf, m.FormDataContentType(), nil
}

// Transcribe 接收可取消上下文、已授权路由、语种与音频采样，返回以毫秒计的相对分段或脱敏错误。
// 只发起一次请求。代理解析完成后重新核对授权，响应体只在内存中解析，禁止在错误里回显识别文字和服务商原始响应。
func (h HostSpeech) Transcribe(ctx context.Context, route application.TutorRoute, lang string, samples []byte) ([]domain.SpeechCue, error) {
	cfg, current, err := h.configuration()
	if err != nil || current != route {
		return nil, errors.New("转写配置已变化")
	}
	client, err := tutorClient(ctx, h.Service, cfg.ViaProxy)
	if err != nil {
		return nil, err
	}
	body, kind, err := speechBody(samples, cfg.ASRModel, lang)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(cfg.ASRBaseURL, "/")+"/audio/transcriptions", body)
	if err != nil {
		return nil, errors.New("转写地址无效")
	}
	req.Header.Set("Content-Type", kind)
	req.Header.Set("Authorization", "Bearer "+cfg.ASRKey())
	if latest, err := h.Destination(); err != nil || latest != route {
		return nil, errors.New("语音授权已过期")
	}
	if err := application.CheckTutorSend(ctx); err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("未取得转写回执")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("转写服务未返回成功状态")
	}
	var payload struct {
		Text     string
		Segments []struct {
			Start, End *float64
			Text       string
		}
	}
	// 一次至多两分钟。只接收完整 JSON，缺失分段时允许用户将整段纯文本作为一条字幕手工校时。
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil || len(raw) > 2<<20 || json.Unmarshal(raw, &payload) != nil || len(payload.Segments) > 500 {
		return nil, errors.New("无法解析转写回执")
	}
	if len(payload.Segments) == 0 {
		return []domain.SpeechCue{{Text: payload.Text, EndMS: int64(len(samples) / 32)}}, nil
	}
	rows := make([]domain.SpeechCue, 0, len(payload.Segments))
	for _, s := range payload.Segments {
		if s.Start == nil || s.End == nil || *s.Start < 0 || *s.End <= *s.Start || *s.End > float64(len(samples))/32000 {
			return nil, errors.New("转写时间超出选区")
		}
		rows = append(rows, domain.SpeechCue{StartMS: int64(math.Round(*s.Start * 1000)), EndMS: int64(math.Round(*s.End * 1000)), Text: s.Text})
	}
	return rows, nil
}
