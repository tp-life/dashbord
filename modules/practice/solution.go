// 解题保护只保存本机密钥与临时运行凭据。草稿正文仍以 draft/slug 同步，密钥和运行凭据均不离开本机服务与当前会话。
package practice

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
)

// draftAccess 只在宿主鉴权后返回。每个库内身份独立生成随机密钥，浏览器只长期保存密文。
type draftAccess struct {
	Scope string `json:"scope"`
	Key   string `json:"key"`
}

// accessFor 接收已认证请求 r，返回当前身份的草稿保护材料或错误。
// 无身份端口或主密钥时不下发密钥，普通在线编辑仍可用。并发首次访问通过唯一约束选择同一份密钥。
func (m *Module) accessFor(r *http.Request) (*draftAccess, error) {
	c := m.Store.wb.Cipher()
	if m.DraftOwner == nil || c == nil {
		return nil, nil
	}
	owner := m.DraftOwner(r)
	if owner == "" {
		return nil, errors.New("当前身份不允许保存草稿")
	}
	ctx := r.Context()
	db := m.Store.wb.DB()
	const q = "SELECT wrapped FROM practice_device_keys WHERE owner=?"
	var wrapped string
	err := db.QueryRowContext(ctx, q, owner).Scan(&wrapped)
	if errors.Is(err, sql.ErrNoRows) {
		var seed [32]byte
		if _, err = rand.Read(seed[:]); err != nil {
			return nil, err
		}
		key := base64.StdEncoding.EncodeToString(seed[:])
		wrapped, err = c.Encrypt(key)
		if err != nil {
			return nil, err
		}
		// 密钥只在初始化时插入，禁止更换已有密钥导致尚未补交的浏览器密文失效。
		if _, err = db.ExecContext(ctx, "INSERT OR IGNORE INTO practice_device_keys(owner,wrapped) VALUES(?,?)", owner, wrapped); err != nil {
			return nil, err
		}
		err = db.QueryRowContext(ctx, q, owner).Scan(&wrapped)
	}
	if err != nil {
		return nil, err
	}
	key, err := c.Decrypt(wrapped)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256([]byte("practice/draft/v1/" + owner + "/" + key))
	return &draftAccess{Scope: hex.EncodeToString(hash[:]), Key: key}, nil
}

// draftVersion 接收草稿指针 d，返回用于乐观并发检查的内容版本，无错误。空代码与尚未保存过必须区分。
func draftVersion(d *PracticeDraft) string {
	if d == nil {
		return "new"
	}
	sum := sha256.Sum256([]byte(d.Code))
	return hex.EncodeToString(sum[:])
}

var errDraftChanged = errors.New("草稿已在其他页面或设备更新，请先比较两个版本")

// saveVersion 接收 ctx、题目标识、代码、原版本（字符串），返回已保存版本或并发、存储错误。
// 在同一短事务读取和写入。网络丢失回执时重复发送完全相同的内容可直接确认，不重复登记。
func (s *Store) saveVersion(ctx context.Context, slug, code, base string) (string, error) {
	// 只取写事务实际替换的旧稿。预先更新缓存会让过期标签页或已回滚的写入破坏其他设备的共同版本。
	var previous *PracticeDraft
	version, err := localWrite(s, func(tx *Store) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		d, err := tx.GetPracticeDraft(slug)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return "", err
		}
		if d != nil && d.Code == code {
			return draftVersion(d), nil
		}
		if base != "" && base != draftVersion(d) {
			return "", errDraftChanged
		}
		next := PracticeDraft{Slug: slug, Code: code}
		if err = tx.SyncUpsertPracticeDraft(next); err != nil {
			return "", err
		}
		previous = d
		tx.recordSyncChange("draft", slug, false)
		return draftVersion(&next), nil
	})
	// 事务返回前已提交正文和登记意图。首稿与相同内容重试均无被替换的草稿，无需更新共同版本。
	if err == nil && previous != nil {
		s.rememberDraft(previous, code)
	}
	return version, err
}

// runProof 把随机运行标识和输入摘要绑定到本机运行结果。运行状态可重建，不参与同步、备份或跨设备认证。
type runProof struct {
	Runner  string
	Result  domain.Verification
	ID      string
	Digest  [32]byte
	Expires time.Time
}

// runDigest 接收题目、代码、自定义用例与比较方式，返回输入摘要。输入仅含字符串、切片和布尔值，不存在不可编码类型。
func runDigest(slug, code string, cases []TestCase, unordered bool) [32]byte {
	if len(cases) == 0 {
		cases = nil
	}
	raw, _ := json.Marshal([]any{slug, code, cases, unordered})
	return sha256.Sum256(raw)
}

// problemVersion 接收题面缓存和实际使用的函数签名，返回确定性的题目版本标识。无缓存时返回空，无法作为验证依据。
func problemVersion(c *PracticeContentCache, meta string) string {
	if c == nil {
		return ""
	}
	raw, _ := json.Marshal([]string{c.Slug, c.HTML, c.SamplesJSON, meta, c.CodeTemplate})
	d := sha256.Sum256(raw)
	return hex.EncodeToString(d[:])
}

// issueRun 接收输入摘要、题目版本、题面样例数量和运行器结果，返回短期标识。缺少题面或不支持运行时不签发。
// 仅在登记或清理内存时加锁，不阻塞其他题目的实际运行。多个标签页的凭据独立有效。
func (m *Module) issueRun(digest [32]byte, version string, samples int, res *RunResult) string {
	if version == "" || !res.Supported || res.CompileOK && res.TotalCount == 0 {
		return ""
	}
	// 混合运行中有可核对的实际错误仍需记录。其余用例都成功、仅缺期望时不签发成绩，防止自评污染错题本。
	observed := 0
	for _, c := range res.Cases {
		if c.Observed {
			observed++
		}
	}
	if observed > 0 && observed+res.PassedCount == res.TotalCount {
		return ""
	}
	result := "failed"
	if !res.CompileOK {
		result = "compile"
	} else if res.PassedAll && res.TotalCount > 0 {
		result = "passed"
	}
	m.runMu.Lock()
	defer m.runMu.Unlock()
	now := m.now()
	if m.proofs == nil {
		m.proofs = make(map[string]runProof)
	}
	for key, v := range m.proofs {
		if !v.Expires.After(now) || len(m.proofs) >= 1024 {
			delete(m.proofs, key)
		}
	}
	id := uuid.NewString()
	m.proofs[id] = runProof{ID: id, Runner: res.Runner, Digest: digest, Result: domain.Verification{Result: result, Version: version, At: now.UTC().Unix(), Samples: min(res.TotalCount, samples), Total: res.TotalCount, Passed: res.PassedCount}, Expires: now.Add(6 * time.Hour)}
	return id
}

// verifiedRun 接收凭据、题目标识、代码及当前用例，返回匹配的本机运行摘要。仅从本机读取，绝不为提交重新联网抓题。
// 题面是可再生缓存，无法与主库共用事务。以提交时读到的版本为准，读取失败、过期或输入改变均保留为未验证。
func (m *Module) verifiedRun(id, slug, code string, cases []TestCase) *domain.Verification {
	if id == "" {
		return nil
	}
	flags, err := m.Store.GetPracticeProblemFlags(slug)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil
	}
	cached, err := m.Store.GetPracticeContentCache(slug)
	if err != nil || cached == nil {
		return nil
	}
	meta := cached.MetaJSON
	problem, err := m.Store.GetPracticeProblem(slug)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil
	}
	if problem != nil && problem.Meta != "" {
		meta = problem.Meta
	}
	digest := runDigest(slug, code, cases, flags != nil && flags.UnorderedCmp)
	m.runMu.Lock()
	p, ok := m.proofs[id]
	m.runMu.Unlock()
	if !ok || !p.Expires.After(m.now()) || p.Digest != digest || p.Result.Version != problemVersion(cached, meta) {
		return nil
	}
	// 运行后镜像升级或权限关闭使旧凭据失效。兼容不带镜像版本的既有评估记录。
	if p.Runner != "" {
		if version, reason := labEnvironment(context.Background(), "go"); reason != "" || version != p.Runner {
			return nil
		}
	}
	return &p.Result
}
