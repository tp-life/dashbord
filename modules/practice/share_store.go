// 分享包只同步导入保护点和各类型实际采纳的记录。清单、选中项、文件预览、原始字节和下载许可均为一次性本地输入。
package practice

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"

	"dashbord/modules/practice/domain"
	"github.com/tp-life/workbench/syncer"
)

const shareEntity = "share_receipt"

// PublicCards 无参数，返回当前读取快照内的手写卡和已公开导入卡或查询错误。只转换公开字段，面试、待批准和外部来源不具备转发权限。
func (s *Store) PublicCards() ([]domain.PortableCard, error) {
	rows, err := s.ListPracticeCards("", "")
	if err != nil {
		return nil, err
	}
	var out []domain.PortableCard
	for _, r := range rows {
		if (r.SourceKind == "manual" || r.SourceKind == "card_pack") && r.Status != "pending" {
			out = append(out, portableCard(r))
		}
	}
	return out, nil
}

// ShareReceipts 接收可选回执号，返回保护点集合或读取错误。使用同一事务读取引用，禁止根据本机到达顺序推导批次先后。
func (s *Store) ShareReceipts(id string) ([]domain.ShareReceipt, error) {
	if id == "" {
		return reportRows[domain.ShareReceipt](s, "SELECT body FROM practice_share_receipts ORDER BY id")
	}
	return reportRows[domain.ShareReceipt](s, "SELECT body FROM practice_share_receipts WHERE id=?", id)
}

// decodeShare 接收同步或快照记录，返回严格核验的保护点或格式错误。未知字段、删除标志或替换编号均不允许。
func decodeShare(r syncer.ChangeRecord) (domain.ShareReceipt, error) {
	var v domain.ShareReceipt
	d := json.NewDecoder(bytes.NewReader(r.Payload))
	d.DisallowUnknownFields()
	if r.Deleted || len(r.Payload) > 16384 || d.Decode(&v) != nil || d.Decode(new(any)) != io.EOF || v.ID != r.EntityID || v.Validate() != nil || makeRec(shareEntity, v.ID, v).Hash != r.Hash {
		return v, errors.New("分享包保护点或摘要无效")
	}
	return v, nil
}

// applyShare 接收单条不可变回执，返回合入状态及数据库错误。父项可稍后到达，只存保护点，绝不执行文件导入、撤销或回传。
func (s *Store) applyShare(r syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	v, err := decodeShare(r)
	if err != nil {
		return zero, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return zero, err
	}
	// 内容寻址使同键必然对应同一组决定，事务内通过主键解决两端同时选择同一包的重复写入。
	res, err := s.db().Exec("INSERT INTO practice_share_receipts(id,body) VALUES(?,?) ON CONFLICT(id) DO NOTHING", v.ID, string(raw))
	if err != nil {
		return zero, err
	}
	n, err := res.RowsAffected()
	return syncer.ApplyResult{Applied: true, NewHash: r.Hash, NewHLC: r.HLC, NotifyChange: n > 0}, err
}

// AppendShare 接收本地确认后的完整保护点，返回写入或出站登记错误。所有类别共用外层事务，不能提前单独提交回执。
func (s *Store) AppendShare(v domain.ShareReceipt) error {
	if s.tx == nil {
		return errors.New("分享导入缺少事务")
	}
	result, err := s.applyShare(makeRec(shareEntity, v.ID, v))
	if err != nil {
		return err
	}
	if result.NotifyChange {
		s.recordSyncChange(shareEntity, v.ID, false)
	}
	return s.intentErr
}

// checkShareRefs 接收本次完整归档中的保护点和实体清单，返回缺失引用错误。只在归档全部到齐后核验，顺序不影响恢复。
func checkShareRefs(all []domain.ShareReceipt, seen map[[2]string]bool) error {
	kinds := map[string]string{"exercise": "drill", "material": "material_batch", "library": libraryEntity, "subject": subjectEntity, "card": "card_receipt", "route": "revision"}
	imports := map[string]bool{}
	for _, b := range all {
		if b.Undo == "" {
			imports[b.ID] = true
		}
	}
	for _, b := range all {
		if b.Undo != "" && !imports[b.Undo] {
			return errors.New("分享撤销记录缺少原保护点")
		}
		for _, ref := range b.Refs {
			if ref.Kind == "route" && seen[[2]string{"goal", ref.ID}] {
				continue
			}
			if !seen[[2]string{kinds[ref.Kind], ref.ID}] {
				return errors.New("分享保护点缺少对应的学习记录")
			}
		}
	}
	return nil
}
