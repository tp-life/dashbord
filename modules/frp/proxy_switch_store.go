// 本机隧道仓储按配置内容比较版本。读取和启停复用同一行解码方法，不在表中保存临时标识。
package frp

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
)

// errProxyChanged 统一拒绝过期或缺失的隧道，调用方刷新列表后再由用户决定，不自动重发。
var errProxyChanged = errors.New("隧道配置已变化，请刷新后重新确认")

// proxyRevision 接收 p（FrpProxy，解密前的记录副本）及 sealed（string，原密文），返回配置版本或编码错误。
// 只计算当前记录的比较标识，不需要新列。密钥更换应使旧开关失效，不能把明文口令或原始密文交给浏览器。
func proxyRevision(p FrpProxy, sealed string) (string, error) {
	p.Revision, p.SecretKey, p.HTTPPass = "", "", ""
	p.HasHTTPPass, p.SecretUnreadable = false, false
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(append(append(raw, 0), sealed...))
	return hex.EncodeToString(sum[:]), nil
}

// switchProxy 接收 ctx（context.Context）、expected（*FrpProxy，已确认的原记录）和 enabled（bool，明确目标）。
// 返回写后记录或版本、事务错误。同一短事务内复核原记录，只更新 enabled。其他进程写入导致快照过期时由 SQLite 拒绝升级写锁。
// 不持有数据库事务等待客户端重载。补偿也要匹配刚写入的版本，防止失败回滚覆盖后来的编辑或恢复已删除隧道。
func (s *Store) switchProxy(ctx context.Context, expected *FrpProxy, enabled bool) (*FrpProxy, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// read 无参数，从事务快照读取原始行并计算版本，目标失效时返回冲突错误。
	read := func() (*FrpProxy, error) {
		p, err := s.scanFrpProxy(tx.QueryRowContext(ctx, "SELECT "+frpProxyCols+" FROM frp_proxies WHERE id=?", expected.ID))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errProxyChanged
		}
		return p, err
	}
	current, err := read()
	if err != nil {
		return nil, err
	}
	if current.Revision != expected.Revision || current.Enabled == enabled {
		return nil, errProxyChanged
	}
	result, err := tx.ExecContext(ctx, "UPDATE frp_proxies SET enabled=? WHERE id=? AND enabled=?", enabled, current.ID, current.Enabled)
	if err != nil {
		return nil, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, errProxyChanged
	}
	saved, err := read()
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return saved, nil
}
