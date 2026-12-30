// 语音转写复用导师的身份、预算、单次授权、并发与撤销机制。音频只随确认请求短暂保留，不传给文本模型。
package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"dashbord/modules/practice/domain"
)

// SpeechModel 描述语音服务端口。读取配置不产生网络请求，发送仅使用本人预览过的冻结路由。
type SpeechModel interface {
	// Destination 无参数，返回当前语音路由或未配置错误。
	Destination() (TutorRoute, error)
	// Transcribe 接收取消上下文、已核验路由、语种和十六位单声道采样，返回相对时间段或传输错误。不可重试。
	Transcribe(context.Context, TutorRoute, string, []byte) ([]domain.SpeechCue, error)
}

// speechCall 仅在本次 HTTP 请求栈上适配语音端口。预览实例不持有采样，授权表只登记摘要。
type speechCall struct {
	SpeechModel
	audio    []byte
	language string
}

// BindSpeech 接收语音端口、授权输入、采样与是否为提交操作，返回当前请求专用的模型或身份范围错误。
// 每毫秒恰有 16 个两字节采样，长度及摘要必须与预览一致。服务端不接受视频、文件名、容器标签或额外尾部数据。
func BindSpeech(model SpeechModel, in domain.TutorInput, audio []byte, run bool) (TutorModel, error) {
	if model == nil {
		return nil, errors.New("当前工作台未提供语音识别，可继续手动输入或载入字幕")
	}
	_, duration, err := in.SpeechRange()
	if err != nil || (!run && len(audio) > 0) {
		return nil, errors.New("请重新核对转写范围与权限")
	}
	if run {
		sum := sha256.Sum256(audio)
		if int64(len(audio)) != duration*32 || hex.EncodeToString(sum[:]) != in.Speech.Digest {
			return nil, errors.New("音频与预览不一致，请重新试听")
		}
	}
	return speechCall{SpeechModel: model, audio: audio, language: in.Speech.Language}, nil
}

// Generate 接收可取消上下文、已授权语音路由和本地预览，返回相对时间段或错误。空预览、普通对话或无音频不得发起请求。
func (c speechCall) Generate(ctx context.Context, route TutorRoute, p domain.TutorPrompt) (TutorCompletion, error) {
	if !p.Speech || len(c.audio) == 0 {
		return TutorCompletion{}, errors.New("缺少本次授权的音频")
	}
	rows, err := c.Transcribe(ctx, route, c.language, c.audio)
	return TutorCompletion{Segments: rows}, err
}
