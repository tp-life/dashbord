// 笔记所有者在一次快照中核对本轮勾选的页面。授权信息与临时证据不写入笔记、缓存、同步或备份。
package notes

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

const knowledgeSelectionV1 = "notes.knowledge_selection.v1"

// knowledgeChoice 限定所选版本和项目给出的授权根。单篇共享时根就是本页，不允许消费方代入其子页。
type knowledgeChoice struct {
	ID   string    `json:"id"`
	Root string    `json:"root"`
	At   time.Time `json:"at"`
}

// knowledgeDocument 只提供选中页面的标题和正文，不含目录、附件、修订、历史对话或其他页面的摘要。
type knowledgeDocument struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Title   string    `json:"title"`
	Content string    `json:"content"`
}

// readKnowledgeSelection 接收 ctx（请求上下文）、caller（宿主调用者）、arg（所选版本的 JSON 消息）。
// 返回按请求顺序排列的正文证据字节或拒绝错误。任何单篇失效都整批拒绝，不泄露哪一项被保护或已删除。
func (m *Module) readKnowledgeSelection(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	raw, ok := arg.(json.RawMessage)
	var choices []knowledgeChoice
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "projects" || !ok || len(raw) > 16384 || json.Unmarshal(raw, &choices) != nil {
		return nil, broker.ErrCapabilityDenied
	}
	docs, err := m.st.selectedKnowledge(ctx, choices)
	if err != nil {
		return nil, broker.ErrCapabilityDenied
	}
	return json.Marshal(docs)
}

// selectedKnowledge 接收 ctx（取消上下文）和 choices（最多三个明确版本），返回全部已核实页面或授权、读取错误。
// 所有祖先关系、标题、正文和版本均来自同一只读事务，无需写锁。先验证范围，再读取内容，不能先截断再脱敏。
func (s *Store) selectedKnowledge(ctx context.Context, choices []knowledgeChoice) ([]knowledgeDocument, error) {
	if len(choices) == 0 || len(choices) > 3 {
		return nil, broker.ErrCapabilityDenied
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	seen := map[string]bool{}
	for _, item := range choices {
		if item.ID == "" || item.Root == "" || item.At.IsZero() || seen[item.ID] || item.ID != strings.TrimSpace(item.ID) {
			return nil, broker.ErrCapabilityDenied
		}
		seen[item.ID] = true
		protection, valid, err := protectionWithin(ctx, tx, item.ID, item.Root)
		if err != nil || !valid || protection.Trashed || protection.EffectiveLocked || protection.EffectiveAIExclude {
			return nil, broker.ErrCapabilityDenied
		}
	}
	docs := make([]knowledgeDocument, len(choices))
	for i, item := range choices {
		doc := &docs[i]
		err := tx.QueryRowContext(ctx, `SELECT id,updated_at,title,content FROM notes_pages
 WHERE id=? AND length(CAST(content AS BLOB))<=65536 AND length(CAST(title AS BLOB))<=4096`, item.ID).Scan(&doc.ID, &doc.At, &doc.Title, &doc.Content)
		if err != nil || !doc.At.Equal(item.At) {
			return nil, broker.ErrCapabilityDenied
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return docs, nil
}
