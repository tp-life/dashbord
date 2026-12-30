// 卡片交换用例在调用方的事务内重读牌组和保护点。格式解析、存储及多端传输均由适配器负责。
package application

import (
	"dashbord/modules/practice/domain"
	"fmt"
)

// CardExchangeRepository 是学习模块自有卡片的事务端口，不能读取其他模块或面试卡。
type CardExchangeRepository interface {
	// CardInventory 接收目标牌组或空串，返回普通卡、保护点和读取错误。
	CardInventory(string) ([]domain.CardHead, []domain.CardReceipt, error)
	// AppendCardReceipt 接收不可变回执，返回存储或出站登记错误。
	AppendCardReceipt(domain.CardReceipt) error
	// ApplyCardMutation 接收已核对的单卡变更，返回版本或写入错误。
	ApplyCardMutation(domain.CardMutation) error
}

// CardExchangeResult 区分预检、批次列表与提交回执，重放不重复触发刷新。
type CardExchangeResult struct {
	Preview  *domain.CardPreview     `json:"preview,omitempty"`
	History  []domain.CardProtection `json:"history,omitempty"`
	ID       string                  `json:"id,omitempty"`
	IDs      []string                `json:"ids,omitempty"`
	Replayed bool                    `json:"replayed,omitempty"`
}

// ExchangeCards 接收事务仓储、动作、目标、预检摘要、批次号及行选择，返回业务结果或失败原因。保护点与卡片必须全部提交或全部回滚。
func ExchangeCards(repo CardExchangeRepository, action, deck, digest, batch string, items []domain.IncomingCard, picks []domain.CardPick) (CardExchangeResult, error) {
	var out CardExchangeResult
	cards, receipts, err := repo.CardInventory(deck)
	if err != nil {
		return out, err
	}
	var receipt domain.CardReceipt
	var changes []domain.CardMutation
	switch action {
	case "preview", "import":
		view, err := domain.InspectCards(deck, items, cards, receipts)
		if err != nil {
			return out, err
		}
		if action == "preview" {
			out.Preview = &view
			return out, nil
		}
		receipt, changes, err = view.Confirm(deck, digest, picks, cards, receipts)
		if err != nil {
			return out, err
		}
		out.ID = receipt.ID
		for _, e := range receipt.Entries {
			out.IDs = append(out.IDs, e.ID)
		}
	case "history", "undo":
		list := domain.CardProtections(receipts, cards)
		if action == "history" {
			out.History = list
			return out, nil
		}
		for _, p := range list {
			if p.ID != batch {
				continue
			}
			if p.Reason != "" {
				return out, domain.ExchangeIssue(p.Reason)
			}
			out.ID = batch
			receipt = p.UndoReceipt()
			changes = p.Writes
		}
		if out.ID == "" {
			return out, domain.ExchangeIssue("请刷新卡片导入记录")
		}
	default:
		return out, domain.ExchangeIssue("未知卡片交换操作")
	}
	if len(changes) == 0 {
		out.Replayed = true
		return out, nil
	}
	if err = repo.AppendCardReceipt(receipt); err != nil {
		return out, domain.ExchangeIssue("无法保存卡包保护点，未更改卡片")
	}
	for i, c := range changes {
		if err = repo.ApplyCardMutation(c); err != nil {
			index := i
			if action == "import" {
				index = picks[i].Index
			}
			return out, domain.ExchangeIssue(fmt.Sprintf("第 %d 项写入失败，本批已回滚", index+1))
		}
	}
	return out, nil
}
