// 个人导出是一份主动保存的明文副本。备份许可只限定可选上限，不能代替本次对文件内容的核对。
package domain

import "errors"

// PersonalSelection 只描述本次导出的额外范围。普通学习记录始终包含，不接受任意实体编号绕过所属分类。
type PersonalSelection struct {
	Interviews bool `json:"interviews"`
	Memories   bool `json:"memories"`
}

// Check 接收已生效的本机备份范围 allowed（PersonalSelection），返回选项越权错误，合法时返回空。
// 同步与模型读取许可都不能扩大明文副本范围。两个敏感类别独立选择，撤权时拒绝整次请求以便本人重新核对。
func (p PersonalSelection) Check(allowed PersonalSelection) error {
	if p.Interviews && !allowed.Interviews || p.Memories && !allowed.Memories {
		return errors.New("所选内容未获本机备份许可，请重新核对导出范围")
	}
	return nil
}
