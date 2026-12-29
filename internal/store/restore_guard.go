// 恢复前副本仅用于本机故障恢复。使用宿主已有主密钥保护，不登记出站、不进入整机备份或诊断数据。
package store

import (
	"bytes"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// guardPrefix 区分本机保护副本与其他受同一主密钥保护的值，验证时不接受历史明文格式。
const guardPrefix = "dashbord/pre-restore/v1\n"

// SaveRestoreGuard 用 dir（宿主数据目录）保存 raw（完整模块快照字节），返回文件名或持久化、校验错误。
// 每次使用独立临时文件，避免同秒恢复覆盖旧副本。写入、同步、关闭和解密回读都成功后才公开正式文件。
func (s *Store) SaveRestoreGuard(dir string, raw []byte) (string, error) {
	if dir == "" || len(raw) == 0 || s.cipher == nil {
		return "", errors.New("本机安全副本缺少目录、内容或密钥")
	}
	sealed, err := s.cipher.Encrypt(guardPrefix + string(raw))
	if err != nil {
		return "", err
	}
	root := filepath.Join(dir, "pre-restore-backups")
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return "", errors.New("安全副本目录不可用")
	}
	f, err := os.CreateTemp(root, ".pending-*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.WriteString(sealed); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	// 必须验证文件系统中的实际字节。加密前的内存副本无法证明磁盘写入完整。
	loaded, err := s.readRestoreGuard(tmp)
	if err != nil || !bytes.Equal(raw, loaded) {
		return "", errors.New("安全副本回读校验失败")
	}
	// 在同一目录内改名发布，避免跨卷复制。随机标识与设备和时间无关，也不要求外置卷支持硬链接。
	name := "pre-restore-" + rand.Text() + ".enc"
	if err = os.Rename(tmp, filepath.Join(root, name)); err != nil {
		return "", err
	}
	// 目录同步使文件名也持久化。Windows 不支持目录 Sync，文件本身已在发布前同步。
	if runtime.GOOS != "windows" {
		d, err := os.Open(root)
		if err != nil {
			return "", err
		}
		defer d.Close()
		if err = d.Sync(); err != nil {
			return "", err
		}
	}
	return name, nil
}

// readRestoreGuard 读取 path（本机副本路径），返回解密后的快照字节或读取、认证、格式错误。
// 仅存储层内部使用，不把任意文件读取或解密能力暴露给模块或浏览器。
func (s *Store) readRestoreGuard(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return s.decodeRestoreGuard(data)
}

// decodeRestoreGuard 接收 data（副本密文），返回认证并核对用途后的原始内容，失败时不返回部分数据。
func (s *Store) decodeRestoreGuard(data []byte) ([]byte, error) {
	plain, err := s.cipher.Decrypt(string(data))
	if err != nil {
		return nil, err
	}
	body, ok := strings.CutPrefix(plain, guardPrefix)
	if !ok || body == "" {
		return nil, errors.New("本机安全副本格式错误")
	}
	return []byte(body), nil
}
