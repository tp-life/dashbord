// 标题和图标可与正文一起保护。密文封装在现有 lock_data 或修订 sealed 中，沿用 notes 同步及备份，
// 不新增独立字段、偏好或密钥。明文列只有固定占位符，因此目录、搜索和无授权的快照无需读取解锁会话。
package notes

import (
	"bytes"
	"encoding/binary"
	"errors"
)

const hiddenNoteTitle = "已加密笔记"
const metadataVersion = "DASHBORD-NOTE-META\x01"

// metadataSealed 接收密文字节 sealed，返回是否采用隐藏元信息的版本，无错误。
// 版本标识同时纳入认证域，移除或添加前缀都会使认证失败，旧版纯正文密文仍按原格式读取。
func metadataSealed(sealed []byte) bool { return bytes.HasPrefix(sealed, []byte(metadataVersion)) }

// sealPage 接收 key（[]byte，会话密钥）、id、body、title、icon（string，页面信息）和 hide（bool，隐藏开关）。
// 返回与旧版兼容的正文密文或含元信息的密文，字段超限及加密失败时返回错误。
// 标题和图标先校验字符数，再以字节长度分隔。正文不经 JSON 转义，避免接近 4 MB 时意外放大。
func sealPage(key []byte, id, body, title, icon string, hide bool) ([]byte, error) {
	if !hide {
		return seal(key, []byte(body), noteAAD(id))
	}
	n := Note{Title: title, Icon: icon, Content: body}
	if err := validateNote(&n); err != nil {
		return nil, err
	}
	payload := make([]byte, 4, 4+len(n.Title)+len(n.Icon)+len(body))
	binary.BigEndian.PutUint16(payload, uint16(len(n.Title)))
	binary.BigEndian.PutUint16(payload[2:], uint16(len(n.Icon)))
	payload = append(payload, n.Title...)
	payload = append(payload, n.Icon...)
	payload = append(payload, body...)
	enc, err := seal(key, payload, append([]byte(metadataVersion), noteAAD(id)...))
	if err != nil {
		return nil, err
	}
	return append([]byte(metadataVersion), enc...), nil
}

// openPage 使用 key、sealed、aad（均为 []byte，密钥、密文和认证数据）读取正文。
// 可选 n（*Note）只在完整认证和长度核验通过后接收标题与图标，绝不向无会话列表回填明文。
// 返回正文或密钥、损坏错误。调用方未请求元信息时只返回正文，避免历史调用者误把标题当作正文。
func openPage(key, sealed, aad []byte, n *Note) ([]byte, error) {
	if !metadataSealed(sealed) {
		return unsealRaw(key, sealed, aad)
	}
	raw, err := unsealRaw(key, sealed[len(metadataVersion):], append([]byte(metadataVersion), aad...))
	if err != nil {
		return nil, err
	}
	if len(raw) < 4 {
		return nil, errors.New("加密页面元信息不完整")
	}
	titleEnd := 4 + int(binary.BigEndian.Uint16(raw))
	iconEnd := titleEnd + int(binary.BigEndian.Uint16(raw[2:]))
	if iconEnd > len(raw) {
		return nil, errors.New("加密页面元信息长度无效")
	}
	if n != nil {
		n.Title, n.Icon, n.HideMetadata = string(raw[4:titleEnd]), string(raw[titleEnd:iconEnd]), true
	}
	return raw[iconEnd:], nil
}

// unseal 兼容旧版的正文、附件和其他加密对象。key、sealed、aad 为字节切片。
// 返回已认证内容或解密错误，隐藏标题和图标只通过显式传入接收对象的 openPage 读取。
func unseal(key, sealed, aad []byte) ([]byte, error) { return openPage(key, sealed, aad, nil) }

// sealInheritedPage 将 n（*Note，新页面）和 body（string，已改写附件引用）封装进父页保护范围。
// parent 为已验证的父页锁，key 为对应会话密钥。返回独立页面密文及错误，不在数据库创建明文中间页。
func sealInheritedPage(n *Note, body string, parent *NoteLock, key []byte) (NoteLock, error) {
	n.HideMetadata = metadataSealed(parent.Sealed)
	b, err := sealPage(key, n.ID, body, n.Title, n.Icon, n.HideMetadata)
	if err != nil {
		return NoteLock{}, err
	}
	return NoteLock{Salt: parent.Salt, Iter: parent.Iter, Sealed: b}, nil
}

// openRevisionPage 用 key（[]byte，会话密钥）校验 sealed（[]byte，历史密文）与 id（string，原页标识）的绑定。
// 成功时更新 rev（*NoteRevisionDetail）的历史标题和图标并返回历史正文，认证失败时原样返回错误。
func openRevisionPage(key, sealed []byte, id string, rev *NoteRevisionDetail) ([]byte, error) {
	var info Note
	raw, err := openPage(key, sealed, noteAAD(id), &info)
	if err == nil && info.HideMetadata {
		rev.Title, rev.Icon = info.Title, info.Icon
	}
	return raw, err
}
