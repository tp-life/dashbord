package rss

import (
	"context"
	"errors"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/rss/contract"
)

// provideChats publishes rss.get_chat.v1 / rss.save_chat.v1 so 书架 keeps its reading-companion
// conversations in the shared reading_chats table without host wiring (compiled_only).
func (m *Module) provideChats(b *broker.Broker) {
	_ = contract.GetChatV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:       "读取伴读对话",
		Description: "按主题读取本机保存的 AI 伴读对话（书架、文章共用，仅本机）",
		Effect:      "read",
		Visibility:  "compiled_only",
	}, func(_ context.Context, _ broker.Caller, req contract.GetChatReq) (contract.Chat, error) {
		subject := strings.TrimSpace(req.Subject)
		turns, err := m.st.GetReadingChat(subject)
		if err != nil {
			return contract.Chat{}, err
		}
		out := contract.Chat{Subject: subject, Turns: make([]contract.ChatTurn, len(turns))}
		for i, t := range turns {
			out.Turns[i] = contract.ChatTurn{Role: t.Role, Content: t.Content, Quote: t.Quote}
		}
		return out, nil
	})

	_ = contract.SaveChatV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:       "保存伴读对话",
		Description: "按主题覆盖本机保存的 AI 伴读对话，空对话即删除（仅本机，不同步）",
		Effect:      "write",
		Visibility:  "compiled_only",
	}, func(_ context.Context, _ broker.Caller, req contract.Chat) (contract.SaveChatRes, error) {
		subject := strings.TrimSpace(req.Subject)
		if subject == "" {
			return contract.SaveChatRes{}, errors.New("subject 不能为空")
		}
		turns := make([]ReadingChatTurn, len(req.Turns))
		for i, t := range req.Turns {
			turns[i] = ReadingChatTurn{Role: t.Role, Content: t.Content, Quote: t.Quote}
		}
		return contract.SaveChatRes{}, m.st.SaveReadingChat(subject, turns)
	})
}
