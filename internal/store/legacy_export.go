// 宿主只读迁移出口。冻结的 schema 29 由宿主保留，连接器只接收固定的便携字段，不能提交查询或访问数据库。
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// ExportLegacyWatchArchive 接受 ctx（请求上下文），返回历史备份的版本化 JSON 或数据库、解密、编码错误。
// 旧实例可能仍在写库，单个只读事务保证三个集合和偏好使用同一快照。无需排他锁，不执行迁移或产生同步变更。
func (s *Store) ExportLegacyWatchArchive(ctx context.Context) (json.RawMessage, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// schema 29 只有一次性提醒，运行过后续版本的老库另有冷却列。只判断列是否存在，不能为了读取而补列。
	var cooldown bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('market_alerts') WHERE name='cooldown_min')").Scan(&cooldown); err != nil {
		return nil, err
	}
	field := "0 AS cooldown_min"
	if cooldown {
		field = "cooldown_min"
	}
	out := map[string]any{"version": 1}
	for key, query := range map[string]string{
		"items":  `SELECT ref,board,name,group_name AS "group",sort_order,created_at FROM market_watchlist ORDER BY board,sort_order,ref`,
		"links":  `SELECT ref,note_id,created_at FROM market_note_links ORDER BY ref,note_id`,
		"alerts": `SELECT id,ref,name,kind,value,note,enabled,triggered_at,triggered_price,created_at,` + field + ` FROM market_alerts ORDER BY id`,
	} {
		rows, err := readLegacyRows(ctx, tx, query)
		if err != nil {
			return nil, err
		}
		out[key] = rows
	}
	// 不导出加密容器、其他设置或本机路径。无旧设置时使用旧协议的缺省值。
	settings := json.RawMessage(`{"up_color":"red","ticker":{"boards":"both","speed":"normal"}}`)
	var sealed string
	err = tx.QueryRowContext(ctx, "SELECT value_enc FROM app_settings WHERE key='market'").Scan(&sealed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if sealed != "" {
		if s.cipher != nil {
			sealed, err = s.cipher.Decrypt(sealed)
			if err != nil {
				return nil, err
			}
		}
		if sealed != "" {
			settings = json.RawMessage(sealed)
		}
	}
	out["settings"] = settings
	return json.Marshal(out)
}

// readLegacyRows 输入请求上下文 ctx、共享只读事务 tx 和内部固定 SQL query，返回可序列化的行或读取错误。
// 按驱动类型读取日期以保持原时区和精度；旧 SQLite 布尔字段需转换为协议要求的 JSON 布尔值。
func readLegacyRows(ctx context.Context, tx *sql.Tx, query string) ([]map[string]any, error) {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	values := make([]any, len(keys))
	dest := make([]any, len(keys))
	var enabled bool
	for i, k := range keys {
		dest[i] = &values[i]
		if k == "enabled" {
			dest[i] = &enabled
		}
	}
	for rows.Next() {
		if err = rows.Scan(dest...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(keys))
		for i, k := range keys {
			row[k] = values[i]
			if k == "enabled" {
				row[k] = enabled
			}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
