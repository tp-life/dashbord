//go:build !((darwin || linux) && (arm64 || amd64)) && !(windows && amd64)

package localmodels

import (
	"fmt"
	"runtime"
)

// NativeEngine 封装本平台的原生模型及复用音色句柄。
type NativeEngine struct{}

// OpenNativeEngine 使用库路径、数据目录、两份权重路径字符串和整数线程数初始化引擎，返回引擎实例或平台、动态链接及加载错误。
func OpenNativeEngine(_, _, _, _ string, _ int) (*NativeEngine, error) {
	return nil, fmt.Errorf("当前平台 %s/%s 不支持 NeuTTS Mini 1 原生推理库", runtime.GOOS, runtime.GOARCH)
}

// Version 无参数，返回已加载的原生库版本，未加载时返回空串。
func (*NativeEngine) Version() string { return "" }

// Compute 无参数，返回当前计算后端，无法读取时返回平台默认值。
func (*NativeEngine) Compute() string { return "" }

// Synthesize 根据音色标识、文件、参考文本、语言、正文和正文语言字符串以及无符号随机种子合成，返回浮点采样、截断标志和引擎错误。
func (*NativeEngine) Synthesize(_, _, _, _, _, _ string, _ uint64) ([]float32, bool, error) {
	return nil, false, fmt.Errorf("当前平台 %s/%s 不支持 NeuTTS Mini 1 原生推理库", runtime.GOOS, runtime.GOARCH)
}

// Close 无参数，按音色、模型、动态库的顺序释放资源，返回卸载错误，可重复关闭。
func (*NativeEngine) Close() error { return nil }
