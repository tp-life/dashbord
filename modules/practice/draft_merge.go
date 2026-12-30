// 同题代码草稿的共同版本只作本机合并优化，密文缓存损坏或缺失时退回双版本核对。
package practice

import (
	"dashbord/modules/practice/domain"
	"encoding/json"
	"errors"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// draftAncestor 将基线、题目标识与已知后继摘要一起加密，拒绝混用其他题目或旧编辑链的缓存。
type draftAncestor struct {
	Slug, HLC, Code, Child string
}

// priorDraft 接收题目标识字符串，返回已解密的本机缓存。无可用密钥、缓存故障和不匹配均返回空指针。
// 单库模式复用当前事务，分库模式只读一行；该缓存不决定主数据的版本或身份。
func (s *Store) priorDraft(slug string) *draftAncestor {
	c, cache := s.wb.Cipher(), s.cacheDB()
	if c == nil || cache == nil {
		return nil
	}
	var db practiceDB = cache
	if cache == s.wb.DB() {
		db = s.db()
	}
	var value string
	if db.QueryRow("SELECT wrapped FROM practice_draft_ancestor WHERE slug=?", slug).Scan(&value) != nil {
		return nil
	}
	raw, err := c.Decrypt(value)
	var prior draftAncestor
	if err != nil || json.Unmarshal([]byte(raw), &prior) != nil || prior.Slug != slug || prior.HLC == "" {
		return nil
	}
	return &prior
}

// rememberDraft 接收已替换的原稿 old（*PracticeDraft）和已提交正文 code（string），无返回值。仅在事务外引用宿主同步账本，不持有主库写锁。
// 缓存写入和业务写入允许独立失败。合入时必须同时匹配子版本与共同父版本，误写或竞争只能减少自动合并机会。
func (s *Store) rememberDraft(old *PracticeDraft, code string) {
	c, cache := s.wb.Cipher(), s.cacheDB()
	if s.tx != nil || c == nil || cache == nil || s.wb.SyncTables == nil || old == nil || max(len(old.Code), len(code)) > 1<<20 {
		return
	}
	slug := old.Slug
	state, err := s.wb.GetSyncState(SyncModPractice, "draft", slug)
	if err != nil || state == nil || state.Deleted || state.BaseHash == "" || state.BaseHLC == "" {
		return
	}
	// 另一个标签页可能先完成了后续保存。若当前正文已变化，不用较早返回的写入覆盖它的缓存。
	current, err := s.GetPracticeDraft(slug)
	if err != nil || current.Code != code {
		return
	}
	_, hash := marshalAndHash(practiceDraftPayload{Code: old.Code})
	prior := &draftAncestor{Slug: slug, HLC: state.BaseHLC, Code: old.Code}
	// 离线连续保存仅前移子版本摘要，不能把上一次未推送的内容当成另一设备见过的基线。
	if hash != state.BaseHash {
		prior = s.priorDraft(slug)
		if prior == nil || prior.Child != hash || prior.HLC != state.BaseHLC {
			return
		}
		if _, h := marshalAndHash(practiceDraftPayload{Code: prior.Code}); h != state.BaseHash {
			return
		}
	}
	_, prior.Child = marshalAndHash(practiceDraftPayload{Code: code})
	raw, err := json.Marshal(prior)
	if err != nil {
		return
	}
	wrapped, err := c.Encrypt(string(raw))
	if err != nil {
		return
	}
	// 每道题仅保留一份加密基线。缓存库忙、空间不足时不阻止用户保存草稿。
	_, _ = cache.Exec("INSERT INTO practice_draft_ancestor(slug,wrapped) VALUES(?,?) ON CONFLICT(slug) DO UPDATE SET wrapped=excluded.wrapped", slug, wrapped)
}

// applyDraft 接收远端变更、同步基线、设备选项及已解码代码，返回合入决定或主库错误。
// 父版本不明确或改动相交时，复用内核冲突中心保存两份原文。合并只写当前事务，由引擎决定是否发布新文本。
func (a *PracticeAdapter) applyDraft(rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts, p practiceDraftPayload) (syncer.ApplyResult, error) {
	cur, err := a.st.GetPracticeDraft(rec.EntityID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return syncer.ApplyResult{}, err
	}
	var raw json.RawMessage
	var hash string
	if cur != nil {
		raw, hash = marshalAndHash(practiceDraftPayload{Code: cur.Code})
		// 首次接入旧库时已存在的草稿没有可信时钟，必须保留冲突副本，避免把它解释为干净设备。
		if base == nil || base.BaseHash == "" && !base.LocalDirty && !base.Deleted {
			base = &wbstore.SyncState{LocalDirty: true}
		}
		decision := syncer.DecideEntity(syncer.DecideInput{Rec: rec, Base: base, LocalExists: true, LocalHash: hash, LocalDeviceID: opts.LocalDeviceID, SupportsMerge: true})
		if decision.Kind == syncer.DecisionMerge && rec.BaseHLC != "" && !base.Deleted {
			prior := a.st.priorDraft(rec.EntityID)
			if prior != nil && prior.Child == hash && prior.HLC == rec.BaseHLC {
				_, parentHash := marshalAndHash(practiceDraftPayload{Code: prior.Code})
				// 双端已经各自推送时，账本指向本机子版本。其余情况必须仍指向双方共同的父版本。
				if (decision.BothPushed && base.BaseHash == hash) || (parentHash == base.BaseHash && base.BaseHLC == prior.HLC) {
					if code, ok := domain.MergeDraft(prior.Code, cur.Code, p.Code); ok {
						if code != cur.Code {
							if err = a.st.SyncUpsertPracticeDraft(PracticeDraft{Slug: rec.EntityID, Code: code}); err != nil {
								return syncer.ApplyResult{}, err
							}
						}
						return syncer.ApplyResult{Applied: true, NeedsPush: code != p.Code, NewHash: rec.Hash, NewHLC: decision.BestHLC, NotifyChange: code != cur.Code}, nil
					}
				}
			}
		}
	}
	return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
		Module: SyncModPractice, EntityType: "draft", Rec: rec, Base: base, Opts: opts,
		// 复用同一事务内的读取结果，冲突中心得到用户实际修改过的完整正文。
		LoadLocal: func() (bool, string, json.RawMessage, string, error) {
			return cur != nil, hash, raw, "代码草稿 " + rec.EntityID, nil
		},
		ApplyRemote: func() (bool, error) {
			err := a.st.SyncUpsertPracticeDraft(PracticeDraft{Slug: rec.EntityID, Code: p.Code})
			return err == nil, err
		},
		DeleteLocal: func() error { return a.st.SyncDeletePracticeDraft(rec.EntityID) },
	})
}
