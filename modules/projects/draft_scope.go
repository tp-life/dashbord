// 本机草稿协议仅在宿主鉴权和项目功能开关内注册。浏览器持有草稿，服务端只管理该用户的专用密钥。
package projects

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
)

// draftScope 将当前用户和本机库绑定到浏览器密文。密钥只经已授权的响应送到当前页面的内存。
type draftScope struct {
	ID  string `json:"scope"`
	Key string `json:"key"`
}

// localDraftScope 接收 ctx（请求上下文）和 owner（宿主认证的库内身份），返回专用范围或随机源、存储、解密错误。
// 主密钥缺席或密文损坏时禁止退回明文，也不覆盖旧密钥，否则本机已有草稿无法解密。
func (s *Store) localDraftScope(ctx context.Context, owner string) (draftScope, error) {
	var zero draftScope
	if strings.TrimSpace(owner) == "" || s.wb == nil || s.wb.Cipher() == nil {
		return zero, errors.New("本机草稿未启用")
	}
	sum := sha256.Sum256([]byte("projects.drafts.v1/" + owner))
	subject := hex.EncodeToString(sum[:])
	var wrapped string
	// 查询只取当前用户的密文。首次初始化用单条条件插入，多个标签页竞争时全部重新读取胜出的密钥。
	// 密钥写入与业务无关，独立提交，不跨随机数生成和加密持有写锁。
	const query = "SELECT wrapped_key FROM projects_local_draft_keys WHERE owner_hash=?"
	err := s.db.QueryRowContext(ctx, query, subject).Scan(&wrapped)
	if errors.Is(err, sql.ErrNoRows) {
		var key [32]byte
		if _, err = rand.Read(key[:]); err != nil {
			return zero, err
		}
		ciphertext, err := s.wb.Cipher().Encrypt(subject + "." + base64.StdEncoding.EncodeToString(key[:]))
		if err != nil {
			return zero, err
		}
		if _, err = s.db.ExecContext(ctx, `INSERT INTO projects_local_draft_keys(owner_hash,wrapped_key) VALUES(?,?) ON CONFLICT(owner_hash) DO NOTHING`, subject, ciphertext); err != nil {
			return zero, err
		}
		if err = s.db.QueryRowContext(ctx, query, subject).Scan(&wrapped); err != nil {
			return zero, err
		}
	} else if err != nil {
		return zero, err
	}
	plain, err := s.wb.Cipher().Decrypt(wrapped)
	if err != nil {
		return zero, err
	}
	key, ok := strings.CutPrefix(plain, subject+".")
	raw, err := base64.StdEncoding.DecodeString(key)
	if !ok || err != nil || len(raw) != 32 {
		return zero, errors.New("草稿密钥与当前用户不匹配")
	}
	id := sha256.Sum256([]byte("projects.drafts.scope.v1/" + plain))
	return draftScope{ID: hex.EncodeToString(id[:]), Key: key}, nil
}

// requestDraftScope 接收 w（响应）与 r（已鉴权请求），返回当前范围和是否可以继续。失败时直接输出脱敏错误。
// 不从客户端提交的用户、项目、路径或令牌推断身份。每次写入重新解析，防止工作区切换后误投。
func (m *Module) requestDraftScope(w http.ResponseWriter, r *http.Request) (draftScope, bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	if m.DraftOwner == nil {
		writeErr(w, http.StatusNotImplemented, errors.New("宿主未提供草稿身份"))
		return draftScope{}, false
	}
	owner := m.DraftOwner(r)
	if strings.TrimSpace(owner) == "" {
		writeErr(w, http.StatusForbidden, errors.New("当前身份不能使用项目草稿"))
		return draftScope{}, false
	}
	scope, err := m.st.localDraftScope(r.Context(), owner)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("无法读取本机草稿密钥"))
		return draftScope{}, false
	}
	// 首次创建或读取密钥可能等待数据库写锁。再次核对授权，避免把旧账号的本机解密材料交给新窗口。
	if r.Context().Err() != nil || m.DraftOwner(r) != owner {
		writeErr(w, http.StatusForbidden, errors.New("工作区身份已变化，请重新打开草稿"))
		return draftScope{}, false
	}
	return scope, true
}

// handleDraftScope 接收 w（响应）和 r（授权请求），成功返回本机草稿范围，无函数返回值，失败由身份入口处理。
func (m *Module) handleDraftScope(w http.ResponseWriter, r *http.Request) {
	if scope, ok := m.requestDraftScope(w, r); ok {
		writeJSON(w, http.StatusOK, scope)
	}
}
