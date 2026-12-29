// 连接用途与目标身份共同限定允许使用的登录方式。领域规则无需访问网络或存储。
package domain

import "fmt"

// ValidateProtocol 检查用途 purpose（string）和协议 protocol（string）的合法配对。
// 匹配返回空，否则返回 ErrInvalidInput，避免桌面档案被当成终端或文件连接。
func ValidateProtocol(purpose, protocol string) error {
	switch purpose {
	case PurposeTerminal:
		if protocol == ProtocolSSH || protocol == ProtocolTailscaleSSH {
			return nil
		}
	case PurposeDesktop:
		if protocol == ProtocolRDP || protocol == ProtocolVNC {
			return nil
		}
	case PurposeFiles:
		if protocol == ProtocolSFTP {
			return nil
		}
	}
	return fmt.Errorf("%w: 用途 %s 不支持协议 %s", ErrInvalidInput, purpose, protocol)
}

// CheckBinding 校验档案所属目标、用途和协议。三个字符串分别表示设备标识、用途和已选协议。
// 匹配时返回空；引用失效或不匹配返回策略错误，禁止借用其他身份的凭据。
func (p *ConnectionProfile) CheckBinding(deviceID, purpose, protocol string) error {
	if p == nil || p.DeviceID != deviceID || p.Purpose != purpose || p.Protocol != protocol {
		return fmt.Errorf("%w: 连接档案与当前设备、用途或协议不匹配，请重新选择", ErrPolicyDenied)
	}
	return ValidateProtocol(purpose, protocol)
}
