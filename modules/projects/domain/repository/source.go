// 源码浏览使用提交中的相对路径，独立于宿主文件系统、编辑器与可选阅读模块。
package repository

import (
	"errors"
	"io/fs"
	"strings"
	"unicode"
)

// CheckSourcePath 输入 name（Git 树内路径，空串表示根目录），返回路径是否能无损用于列表、历史和定位。
// 不自动清理路径，避免把含父目录、反斜线或控制字符的名称解释成另一个文件。
func CheckSourcePath(name string) error {
	if name == "" {
		return nil
	}
	if !fs.ValidPath(name) || name == "." || len(name) > 4096 || strings.Contains(name, "\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return errors.New("源码路径无效")
	}
	for _, part := range strings.Split(name, "/") {
		if strings.EqualFold(part, ".git") {
			return errors.New("不能浏览 Git 管理目录")
		}
	}
	return nil
}
