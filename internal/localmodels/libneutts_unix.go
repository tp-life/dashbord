//go:build (darwin || linux) && (arm64 || amd64)

package localmodels

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

// neuttsOptions 与原生头文件的选项布局一致，保留对齐及保留字段。
type neuttsOptions struct {
	NThreads     int32
	_            int32
	DataDir      *byte
	NeuralEngine int32 // 神经网络加速选项，零为后台加载，一为等待，二为禁用。
	Telemetry    int32 // 零表示关闭遥测。
	Reserved     [4]int32
}

// NativeEngine 封装本平台的原生模型及复用音色句柄。
type NativeEngine struct {
	mu     sync.Mutex
	handle uintptr
	model  uintptr
	voices map[string]uintptr

	fnVersion          func() uintptr
	fnLastError        func() uintptr
	fnModelOpen        func(backbone, decoder *byte, opts *neuttsOptions, out *uintptr) int32
	fnModelClose       func(model uintptr)
	fnModelCompute     func(model uintptr) int32
	fnSupportsLanguage func(model uintptr, lang *byte) int32
	fnVoiceOpen        func(model uintptr, path, transcript, lang *byte, out *uintptr) int32
	fnVoiceClose       func(voice uintptr)
	fnSynthesize       func(model, voice uintptr, text, lang *byte, seed uint64, out *uintptr) int32
	fnAudioSamples     func(audio uintptr, count *uintptr) uintptr
	fnAudioCutShort    func(audio uintptr) int32
	fnAudioFree        func(audio uintptr)
}

// OpenNativeEngine 使用库路径、数据目录、两份权重路径字符串和整数线程数初始化引擎，返回引擎实例或平台、动态链接及加载错误。
func OpenNativeEngine(libPath, dataDir, backbonePath, decoderPath string, threads int) (*NativeEngine, error) {
	handle, err := purego.Dlopen(libPath, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, fmt.Errorf("加载 NeuTTS 运行库失败 (%s): %w", libPath, err)
	}
	e := &NativeEngine{
		handle: handle,
		voices: map[string]uintptr{},
	}
	purego.RegisterLibFunc(&e.fnVersion, handle, "neutts_version")
	purego.RegisterLibFunc(&e.fnLastError, handle, "neutts_last_error")
	purego.RegisterLibFunc(&e.fnModelOpen, handle, "neutts_model_open")
	purego.RegisterLibFunc(&e.fnModelClose, handle, "neutts_model_close")
	purego.RegisterLibFunc(&e.fnModelCompute, handle, "neutts_model_compute")
	purego.RegisterLibFunc(&e.fnSupportsLanguage, handle, "neutts_supports_language")
	purego.RegisterLibFunc(&e.fnVoiceOpen, handle, "neutts_voice_open")
	purego.RegisterLibFunc(&e.fnVoiceClose, handle, "neutts_voice_close")
	purego.RegisterLibFunc(&e.fnSynthesize, handle, "neutts_synthesize")
	purego.RegisterLibFunc(&e.fnAudioSamples, handle, "neutts_audio_samples")
	purego.RegisterLibFunc(&e.fnAudioCutShort, handle, "neutts_audio_cut_short")
	purego.RegisterLibFunc(&e.fnAudioFree, handle, "neutts_audio_free")

	dataDirC := cStringBytes(dataDir)
	backboneC := cStringBytes(backbonePath)
	decoderC := cStringBytes(decoderPath)
	opts := neuttsOptions{
		NThreads:     int32(threads),
		DataDir:      &dataDirC[0],
		NeuralEngine: 2, // 使用本地处理器，避免额外下载加速模型。
		Telemetry:    0, // 禁止上报使用信息。
	}

	// 错误缓冲区绑定系统线程，调用与读取错误之间不能切换线程。
	runtime.LockOSThread()
	status := e.fnModelOpen(&backboneC[0], &decoderC[0], &opts, &e.model)
	var errMsg string
	if status != 0 {
		errMsg = e.lastErrorLocked()
	}
	runtime.UnlockOSThread()
	runtime.KeepAlive(dataDirC)
	runtime.KeepAlive(backboneC)
	runtime.KeepAlive(decoderC)
	runtime.KeepAlive(&opts)

	if status != 0 {
		_ = purego.Dlclose(handle)
		if errMsg == "" {
			errMsg = fmt.Sprintf("status=%d", status)
		}
		return nil, fmt.Errorf("打开 NeuTTS 模型失败: %s", errMsg)
	}
	return e, nil
}

// Version 无参数，返回已加载的原生库版本，未加载时返回空串。
func (e *NativeEngine) Version() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.handle == 0 || e.fnVersion == nil {
		return ""
	}
	return goStringFromPtr(e.fnVersion())
}

// Compute 无参数，返回当前计算后端，无法读取时返回平台默认值。
func (e *NativeEngine) Compute() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.model == 0 || e.fnModelCompute == nil {
		return "cpu"
	}
	switch e.fnModelCompute(e.model) {
	case 1:
		return "cpu (ane loading)"
	case 2:
		return "neural engine"
	default:
		return "cpu"
	}
}

// Synthesize 根据音色标识、文件、参考文本、语言、正文和正文语言字符串以及无符号随机种子合成，返回浮点采样、截断标志和引擎错误。
func (e *NativeEngine) Synthesize(voiceID, voicePath, voiceTranscript, voiceLang, text, textLang string, seed uint64) ([]float32, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.model == 0 {
		return nil, false, errors.New("NeuTTS 模型尚未加载")
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	voiceHandle, ok := e.voices[voiceID]
	if !ok {
		vp := cStringBytes(voicePath)
		vt := cStringBytes(voiceTranscript)
		vl := cStringBytes(voiceLang)
		st := e.fnVoiceOpen(e.model, &vp[0], &vt[0], &vl[0], &voiceHandle)
		runtime.KeepAlive(vp)
		runtime.KeepAlive(vt)
		runtime.KeepAlive(vl)
		if st != 0 {
			return nil, false, fmt.Errorf("加载音色 %s 失败: %s", voiceID, e.lastErrorLocked())
		}
		e.voices[voiceID] = voiceHandle
	}

	txtC := cStringBytes(text)
	langC := cStringBytes(textLang)
	var audio uintptr
	st := e.fnSynthesize(e.model, voiceHandle, &txtC[0], &langC[0], seed, &audio)
	runtime.KeepAlive(txtC)
	runtime.KeepAlive(langC)
	if st != 0 {
		return nil, false, fmt.Errorf("语音合成失败: %s", e.lastErrorLocked())
	}
	defer e.fnAudioFree(audio)

	cutShort := e.fnAudioCutShort(audio) != 0
	var count uintptr
	ptr := e.fnAudioSamples(audio, &count)
	if ptr == 0 || count == 0 {
		return nil, cutShort, errors.New("模型返回了空音频")
	}
	// 先复制浮点采样，原生缓冲区释放后返回值仍需有效。
	src := unsafe.Slice((*float32)(unsafe.Pointer(ptr)), int(count))
	out := make([]float32, len(src))
	copy(out, src)
	return out, cutShort, nil
}

// Close 无参数，按音色、模型、动态库的顺序释放资源，返回卸载错误，可重复关闭。
func (e *NativeEngine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, vh := range e.voices {
		if vh != 0 {
			e.fnVoiceClose(vh)
		}
		delete(e.voices, id)
	}
	if e.model != 0 {
		e.fnModelClose(e.model)
		e.model = 0
	}
	if e.handle != 0 {
		_ = purego.Dlclose(e.handle)
		e.handle = 0
	}
	return nil
}

// lastErrorLocked 无参数，在当前系统线程上读取原生错误，返回说明，缺失时返回空串。
func (e *NativeEngine) lastErrorLocked() string {
	if e.fnLastError == nil {
		return ""
	}
	return goStringFromPtr(e.fnLastError())
}

// cStringBytes 将字符串 s 转成以零结尾的字节切片，供本次原生调用使用，无错误。
func cStringBytes(s string) []byte {
	b := make([]byte, len(s)+1)
	copy(b, s)
	return b
}

// goStringFromPtr 接收原生地址整数 ptr，返回复制后的字符串，空指针返回空串。
func goStringFromPtr(ptr uintptr) string {
	if ptr == 0 {
		return ""
	}
	p := (*byte)(unsafe.Pointer(ptr))
	n := 0
	for n < 4096 {
		if *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) == 0 {
			break
		}
		n++
	}
	return string(unsafe.Slice(p, n))
}
