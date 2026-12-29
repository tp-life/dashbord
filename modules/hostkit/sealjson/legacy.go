// 旧版 JSON 密文的兼容读取和原地修复。表、列和更新范围仅由数据所有者指定。
package sealjson

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tp-life/workbench/crypto"
)

// decodeLegacy 用 c（*crypto.Cipher，本机密钥）逐层打开 stored（string，原始列值）。
// 返回原始 JSON、是否已是单层标准密文及是否可读。解密失败、格式损坏或嵌套过深均保留原值供恢复。
func decodeLegacy(c *crypto.Cipher, stored string) (string, bool, bool) {
	cur := strings.TrimSpace(stored)
	for depth := 0; depth <= 4; depth++ {
		// 保留原始 JSON，避免借助业务结构重新序列化时丢失旧客户端不认识的字段。
		if json.Valid([]byte(cur)) {
			return cur, depth == 1 && strings.HasPrefix(stored, Prefix), true
		}
		if c == nil || depth == 4 || cur == "" {
			break
		}
		switch {
		case strings.HasPrefix(cur, Prefix):
			cur = strings.TrimPrefix(cur, Prefix)
		case strings.HasPrefix(cur, "enc:"):
			cur = strings.TrimPrefix(cur, "enc:")
		case depth > 0:
			// 仅最外层允许早期无前缀的密文，解密得到的损坏明文不能当作下一层继续尝试。
			return "", false, false
		}
		plain, err := c.Decrypt(cur)
		if err != nil {
			break
		}
		cur = strings.TrimSpace(plain)
	}
	return "", false, false
}

// ReadLegacy 使用 c（*crypto.Cipher，可空）把 stored（string，历史列值）读入 dest（any，目标指针）。
// 空列沿用默认值。返回是否解码成功，错误不携带明文或密文，调用方必须中止依赖这些配置的操作。
func ReadLegacy(c *crypto.Cipher, stored string, dest any) bool {
	if strings.TrimSpace(stored) == "" {
		return true
	}
	raw, _, ok := decodeLegacy(c, stored)
	return ok && json.Unmarshal([]byte(raw), dest) == nil
}

// RepairLegacy 使用 db（*sql.DB）和 c（*crypto.Cipher）修复所有者提供的固定 SQL 所选列。
// query（string）按文本主键升序读取主键和受保护列，参数为上一页末键和页大小。
// update（string）依次接收所有受保护列及主键。无密钥时跳过，返回数据库或加密错误。
// 只改变磁盘编码，不改业务版本、不生成同步记录。绝不能从用户输入构造这两个语句。
func RepairLegacy(db *sql.DB, c *crypto.Cipher, query, update string) error {
	if c == nil {
		return nil
	}
	const limit = 64
	var after string
	for {
		// SQLite 在同一事务里读取快照并更新，其他连接抢先写入会导致事务失败，避免覆盖新值。
		// 每页独立提交限制内存和锁持有时间。中断后从头再跑，已规范化的密文不会再次加密。
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		last, count, err := repairPage(tx, c, query, update, after, limit)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if count < limit {
			return nil
		}
		after = last
	}
}

// repairPage 在 tx（*sql.Tx，调用者管理的事务）内用 c（*crypto.Cipher）修复一页。
// query、update 为所有者定义的固定 SQL（string），after（string）为排他下界，limit（int）为页上限。
// 返回页末标识、读取行数及错误。无法辨认的列保持逐字节不变，避免错误密钥破坏可恢复数据。
func repairPage(tx *sql.Tx, c *crypto.Cipher, query, update, after string, limit int) (string, int, error) {
	rows, err := tx.Query(query, after, limit)
	if err != nil {
		return "", 0, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return "", 0, err
	}
	if len(columns) < 2 {
		return "", 0, errors.New("密文修复缺少主键或配置列")
	}
	values := make([]string, len(columns))
	dest := make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}
	var pending [][]any
	count := 0
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return "", 0, err
		}
		count++
		changed := false
		for i := 1; i < len(values); i++ {
			raw, canonical, ok := decodeLegacy(c, values[i])
			if !ok || canonical {
				continue
			}
			enc, err := c.Encrypt(raw)
			if err != nil {
				return "", 0, err
			}
			values[i] = Prefix + enc
			changed = true
		}
		if changed {
			args := make([]any, 0, len(values))
			for _, v := range values[1:] {
				args = append(args, v)
			}
			pending = append(pending, append(args, values[0]))
		}
	}
	if err := rows.Err(); err != nil {
		return "", 0, err
	}
	// 必须先释放游标，避免在扫描期间更新同一张表时漏行或重复读取。
	if err := rows.Close(); err != nil {
		return "", 0, err
	}
	for _, args := range pending {
		if _, err := tx.Exec(update, args...); err != nil {
			return "", 0, err
		}
	}
	return values[0], count, nil
}
