// 导师按既有用途分配模型。分类来自已校验的输入结构，不接受自由指定站点、密钥或任意模型的请求。
package domain

import (
	"errors"
	"regexp"
	"strings"
)

// 模型标识只允许常见的命名空间、版本、量化后缀等字符，避免把完整网址、请求参数或提示正文当成可同步的名称。
var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)

// validateModelNames 无参数，检查可选用途模型名称，返回不合规错误。预算规则在写入、同步和恢复时使用同一约束。
func (l TutorLimits) validateModelNames() error {
	for _, name := range []string{l.LightModel, l.CodeModel, l.ReasonModel} {
		// 常见的模型密钥同样符合名称字符集，必须在写入可同步规则前主动拒绝。
		lower := strings.ToLower(name)
		if name != "" && (strings.HasPrefix(lower, "sk-") || strings.HasPrefix(lower, "gsk_") || strings.HasPrefix(lower, "aiza") || !modelName.MatchString(name) || strings.Contains(name, "//") || strings.Contains(name, "..")) {
			return errors.New("用途模型请填写 128 字符内的公开模型名，不要填写网址或密钥")
		}
	}
	return nil
}

// BindsRoute 无参数，返回是否需要核对宿主默认模型的公开指纹，无异常。
// 变更站点后不能将原先的模型名称自动带到新站点。仅本机限制无须指定模型，始终独立生效。
func (l TutorLimits) BindsRoute() bool {
	return l.InputRate > 0 || l.LightModel != "" || l.CodeModel != "" || l.ReasonModel != ""
}

// ModelFor 接收请求 in（TutorInput），返回已配置的用途模型名。未单设的用途返回空串以使用宿主默认值，无异常。
// 语音由独立接口选路。优先识别明确的代码任务，不能仅凭用户输入的关键词决定服务商或授权范围。
func (l TutorLimits) ModelFor(in TutorInput) string {
	switch in.Purpose {
	case "speech", "job_speech", "english_speech":
		return ""
	case "caption_translation", "card_generation", "job_focus":
		return l.LightModel
	case "code_review", "code_hint", "code_answer", "code_question", "project_review":
		return l.CodeModel
	}
	if in.Mode == "source" || in.Source != nil && (in.Source.Kind == "algorithm" || in.Source.Kind == "lab") {
		return l.CodeModel
	}
	switch in.Purpose {
	case "route", "critique", "cause", "interview_report":
		return l.ReasonModel
	}
	if in.Mode == "principles" {
		return l.ReasonModel
	}
	return ""
}
