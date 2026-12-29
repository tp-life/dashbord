//go:build windows && amd64

package localmodels

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

// neuttsOptions 与原生头文件的选项布局一致，保留对齐及保留字段。
type neuttsOptions struct {
	NThreads     int32
	_            int32
	DataDir      *byte
	NeuralEngine int32
	Telemetry    int32
	Reserved     [4]int32
}

// NativeEngine 封装本平台的原生模型及复用音色句柄。
type NativeEngine struct {
	mu     sync.Mutex
	dll    *syscall.DLL
	model  uintptr
	voices map[string]uintptr

	pVersion       *syscall.Proc
	pLastError     *syscall.Proc
	pModelOpen     *syscall.Proc
	pModelClose    *syscall.Proc
	pModelCompute  *syscall.Proc
	pVoiceOpen     *syscall.Proc
	pVoiceClose    *syscall.Proc
	pSynthesize    *syscall.Proc
	pAudioSamples  *syscall.Proc
	pAudioCutShort *syscall.Proc
	pAudioFree     *syscall.Proc
}

// OpenNativeEngine 使用库路径、数据目录、两份权重路径字符串和整数线程数初始化引擎，返回引擎实例或平台、动态链接及加载错误。
func OpenNativeEngine(libPath, dataDir, backbonePath, decoderPath string, threads int) (*NativeEngine, error) {
	dll, err := syscall.LoadDLL(libPath)
	if err != nil {
		return nil, fmt.Errorf("加载 NeuTTS 运行库失败 (%s): %w", libPath, err)
	}
	find := func(name string) (*syscall.Proc, error) {
		p, perr := dll.FindProc(name)
		if perr != nil {
			return nil, fmt.Errorf("缺少符号 %s: %w", name, perr)
		}
		return p, nil
	}
	e := &NativeEngine{dll: dll, voices: map[string]uintptr{}}
	var ferr error
	if e.pVersion, ferr = find("neutts_version"); ferr != nil {
		_ = dll.Release()
		return nil, ferr
	}
	if e.pLastError, ferr = find("neutts_last_error"); ferr != nil {
		_ = dll.Release()
		return nil, ferr
	}
	if e.pModelOpen, ferr = find("neutts_model_open"); ferr != nil {
		_ = dll.Release()
		return nil, ferr
	}
	if e.pModelClose, ferr = find("neutts_model_close"); ferr != nil {
		_ = dll.Release()
		return nil, ferr
	}
	if e.pModelCompute, ferr = find("neutts_model_compute"); ferr != nil {
		_ = dll.Release()
		return nil, ferr
	}
	if e.pVoiceOpen, ferr = find("neutts_voice_open"); ferr != nil {
		_ = dll.Release()
		return nil, ferr
	}
	if e.pVoiceClose, ferr = find("neutts_voice_close"); ferr != nil {
		_ = dll.Release()
		return nil, ferr
	}
	if e.pSynthesize, ferr = find("neutts_synthesize"); ferr != nil {
		_ = dll.Release()
		return nil, ferr
	}
	if e.pAudioSamples, ferr = find("neutts_audio_samples"); ferr != nil {
		_ = dll.Release()
		return nil, ferr
	}
	if e.pAudioCutShort, ferr = find("neutts_audio_cut_short"); ferr != nil {
		_ = dll.Release()
		return nil, ferr
	}
	if e.pAudioFree, ferr = find("neutts_audio_free"); ferr != nil {
		_ = dll.Release()
		return nil, ferr
	}

	dataDirC := cStringBytes(dataDir)
	backboneC := cStringBytes(backbonePath)
	decoderC := cStringBytes(decoderPath)
	opts := neuttsOptions{
		NThreads:     int32(threads),
		DataDir:      &dataDirC[0],
		NeuralEngine: 2,
		Telemetry:    0,
	}

	runtime.LockOSThread()
	r1, _, _ := e.pModelOpen.Call(
		uintptr(unsafe.Pointer(&backboneC[0])),
		uintptr(unsafe.Pointer(&decoderC[0])),
		uintptr(unsafe.Pointer(&opts)),
		uintptr(unsafe.Pointer(&e.model)),
	)
	var errMsg string
	if int32(r1) != 0 {
		errMsg = e.lastErrorLocked()
	}
	runtime.UnlockOSThread()
	runtime.KeepAlive(dataDirC)
	runtime.KeepAlive(backboneC)
	runtime.KeepAlive(decoderC)
	runtime.KeepAlive(&opts)

	if int32(r1) != 0 {
		_ = dll.Release()
		return nil, fmt.Errorf("打开 NeuTTS 模型失败: %s", errMsg)
	}
	return e, nil
}

// Version 无参数，返回已加载的原生库版本，未加载时返回空串。
func (e *NativeEngine) Version() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pVersion == nil {
		return ""
	}
	r1, _, _ := e.pVersion.Call()
	return goStringFromPtr(r1)
}

// Compute 无参数，返回当前计算后端，无法读取时返回平台默认值。
func (e *NativeEngine) Compute() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.model == 0 || e.pModelCompute == nil {
		return "cpu"
	}
	r1, _, _ := e.pModelCompute.Call(e.model)
	if int32(r1) == 2 {
		return "neural engine"
	}
	return "cpu"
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
		r1, _, _ := e.pVoiceOpen.Call(
			e.model,
			uintptr(unsafe.Pointer(&vp[0])),
			uintptr(unsafe.Pointer(&vt[0])),
			uintptr(unsafe.Pointer(&vl[0])),
			uintptr(unsafe.Pointer(&voiceHandle)),
		)
		runtime.KeepAlive(vp)
		runtime.KeepAlive(vt)
		runtime.KeepAlive(vl)
		if int32(r1) != 0 {
			return nil, false, fmt.Errorf("加载音色 %s 失败: %s", voiceID, e.lastErrorLocked())
		}
		e.voices[voiceID] = voiceHandle
	}

	txtC := cStringBytes(text)
	langC := cStringBytes(textLang)
	var audio uintptr
	r1, _, _ := e.pSynthesize.Call(
		e.model,
		voiceHandle,
		uintptr(unsafe.Pointer(&txtC[0])),
		uintptr(unsafe.Pointer(&langC[0])),
		uintptr(seed),
		uintptr(unsafe.Pointer(&audio)),
	)
	runtime.KeepAlive(txtC)
	runtime.KeepAlive(langC)
	if int32(r1) != 0 {
		return nil, false, fmt.Errorf("语音合成失败: %s", e.lastErrorLocked())
	}
	defer e.pAudioFree.Call(audio)

	cutR1, _, _ := e.pAudioCutShort.Call(audio)
	cutShort := int32(cutR1) != 0
	var count uintptr
	ptr, _, _ := e.pAudioSamples.Call(audio, uintptr(unsafe.Pointer(&count)))
	if ptr == 0 || count == 0 {
		return nil, cutShort, errors.New("模型返回了空音频")
	}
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
			_, _, _ = e.pVoiceClose.Call(vh)
		}
		delete(e.voices, id)
	}
	if e.model != 0 {
		_, _, _ = e.pModelClose.Call(e.model)
		e.model = 0
	}
	if e.dll != nil {
		_ = e.dll.Release()
		e.dll = nil
	}
	return nil
}

// lastErrorLocked 无参数，在当前系统线程上读取原生错误，返回说明，缺失时返回空串。
func (e *NativeEngine) lastErrorLocked() string {
	if e.pLastError == nil {
		return ""
	}
	r1, _, _ := e.pLastError.Call()
	return goStringFromPtr(r1)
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
