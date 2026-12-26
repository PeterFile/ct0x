package platform_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestBotMemoryPromotionBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_BOT_MEMORY_PROMOTION_E2E") != "1" {
		t.Skip("设置 AW_RUN_BOT_MEMORY_PROMOTION_E2E=1 检查 Bot 记忆提升、经验回查和下一轮读取")
	}
	f := newFixture(t)
	bot := f.documentBot(t, "林星")
	user := f.saveDocument(t, bot, f.readDocument(t, bot, domain.UserDocument), "个人偏好先看附录。", "user")
	soul := f.saveDocument(t, bot, f.readDocument(t, bot, domain.SoulDocument), "私有设定先核对页脚。", "soul")
	memory := f.writeMemoryFile(t, f.readDocument(t, bot, domain.MemoryDocument),
		"周报手稿保留批注。\n\n月报手稿保留批注。\n\n未选中的内部备忘。")
	other := f.fixtureChannel(t, "复审", "review-channel")
	readers := make(map[domain.Scope]domain.ID)
	private := []string{user.Content, soul.Content, "memory_source", "source_memory_id", "source_revision"}
	for _, entry := range []struct {
		scope          domain.Scope
		reader, report string
	}{
		{f.scope, "小周", "周报"},
		{other, "小月", "月报"},
	} {
		channel := f
		channel.scope = entry.scope
		readers[entry.scope] = channel.member(t, entry.reader, domain.Permanent).ID
		proposal := channel.memoryProposal(t, bot)
		memory = f.applyBotMemory(t, memory, domain.MemoryAction{
			Action: "approve", CandidateID: proposal.CandidateID, Content: entry.report + "校对底稿含内部页码。",
		}, "approve-"+entry.report)
		private = append(private, proposal.Content, proposal.Source, string(proposal.CandidateID))
	}
	expired := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	memory = f.applyBotMemory(t, memory, domain.MemoryAction{
		Action: "save", Content: "失效的页码规则。", ExpiresAt: &expired,
	}, "expired")
	for _, item := range memory.Items {
		private = append(private, item.Content, string(item.ID), item.SourceRevision)
	}

	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		out := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return out, err
		}
		who, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return out, err
		}
		var turn struct {
			Pending []domain.Message
			State   struct {
				Experience []domain.HistoryRecord `json:"experience"`
			} `json:"context_state"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &turn); err != nil {
			return out, err
		}
		if who.MemberID != readers[who.Scope] || len(turn.Pending) != 1 || turn.Pending[0].SenderID != domain.LocalUser ||
			!strings.Contains(turn.Pending[0].Content, "请复核本频道的项目经验") || len(turn.State.Experience) != 2 {
			t.Error("提升触发了意外运行，或用户询问后未收到本频道的两条经验引用")
			return out, fmt.Errorf("运行成员、触发消息或经验引用不符")
		}
		var answer []string
		for _, ref := range turn.State.Experience {
			value, err := f.s.CallMemberTool(ctx, who, domain.MemberCall{
				Name: domain.ToolReadHistory, Input: domain.ToolReadHistoryInput{SourceID: ref.SourceID},
			})
			page, ok := value.(domain.Page[domain.HistoryRecord])
			if err != nil || !ok || ref.ID == "" || ref.SourceID == "" || len(page.Items) != 1 ||
				page.Items[0].ID != ref.ID || page.Items[0].Kind != "experience" || page.Items[0].OriginalMessageID == "" {
				t.Errorf("成员无法按本轮引用读取经验，错误 %v", err)
				return out, fmt.Errorf("经验回读失败")
			}
			raw, err := json.Marshal(page)
			if err != nil {
				return out, err
			}
			visible := req.Prompt + req.SystemPrompt + string(raw)
			for _, text := range private {
				if strings.Contains(visible, text) {
					t.Error("普通成员的提示或经验回读包含私有资料")
					return out, fmt.Errorf("私有资料泄露")
				}
			}
			answer = append(answer, page.Items[0].Content)
		}
		out.Text = strings.Join(answer, "\n\n")
		end := time.Now().UTC()
		out.FinishedAt = &end
		return out, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_BOT_MEMORY_PROMOTION_EVIDENCE"), "bot-memory-promotion")
	if len(f.p.runs) != len(readers) {
		t.Errorf("只有两个频道的显式提问应唤醒成员，实际运行 %d 次", len(f.p.runs))
	}
	if !reflect.DeepEqual(memory, f.readBotMemory(t, bot)) {
		t.Error("提升改写了 Bot 记忆或其来源")
	}
}
