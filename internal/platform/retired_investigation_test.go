package platform_test

import (
	"net/http"
	"testing"

	"agentworkspace/internal/domain"
)

func TestChannelPolicyRejectsInvestigationRules(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "接话人", domain.Permanent)
	api := libraryAPI(t, f)
	path := channelAPI(f.scope) + "/policy"
	rule := map[string]any{"member_id": member.ID, "keywords": []string{"只有表头"}}
	body := map[string]any{"enabled": true, "allow_preparation": true, "investigation": rule}
	res := libraryRequest(t, api, http.MethodPut, path, "old-policy", "", body)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("旧调查规则未被拒绝，状态码 %d", res.Code)
	}
}

func TestRestartIgnoresQueuedInvestigationAndRoutesNewChat(t *testing.T) {
	f := newFixture(t)
	m := f.message(t, domain.MessageInput{Content: "记录故障", RecipientMemberIDs: []domain.ID{"absent"}}, key("origin")).Message
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.SaveDispatch(domain.DispatchIntent{Scope: m.Scope, Sequence: m.Sequence, MessageID: m.ID,
			SourceID: "investigation:old:-1:turn:" + m.ID, State: "pending", CreatedAt: m.CreatedAt})
	}); err != nil {
		t.Fatal(err)
	}
	reopenFixture(t, &f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	member := f.member(t, "接话人", domain.Permanent)
	const followup = "今天还有哪些消息？"
	f.message(t, domain.MessageInput{Content: followup, RecipientMemberIDs: []domain.ID{member.ID}}, key("followup"))
	if got := runInput(t, nextRun(t, f.p)); got != followup {
		t.Fatalf("重启后接话人收到了错误消息 %q", got)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 0 {
		t.Fatal("重启后旧规则仍触发调查", err)
	}
}
