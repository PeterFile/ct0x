package platform_test

import (
	"database/sql"
	"errors"
	"testing"

	"agentworkspace/internal/domain"
)

func relayWithSpentBudget(t *testing.T, f fixture) (domain.DirectChat, domain.ID, domain.ID) {
	t.Helper()
	source, peer := textRelayChat(t, f)
	cfg := budgetConfig()
	cfg.Limits[0].LimitUSD = .2
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("limit")); err != nil {
		t.Fatal(err)
	}
	id := proposeTextRelay(t, f, source, peer)
	f.directSend(t, source.ID, "核对本周日期")
	nextRun(t, f.p)
	f.directState(t, source.ID, domain.RunSucceeded)
	return source, id, peer
}

func TestBotRelayBudgetAfterProposal(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	source, id, _ := relayWithSpentBudget(t, f)
	confirm := domain.HandoffDecision{Action: "confirm"}
	if _, err := f.s.DecideBotRelay(f.ctx, source.ID, id, confirm, key("expired")); !errors.Is(err, domain.PreconditionFailed) {
		t.Errorf("确认前余额不足未明确拒绝，错误为 %v", err)
	}
	if _, err := f.s.BotRelayReceipt(f.ctx, source.ID, id, confirm, key("expired")); !errors.Is(err, domain.NotFound) {
		t.Fatal("未执行的审批产生了成功回执", err)
	}
	if v, err := f.s.BotRelay(f.ctx, source.ID, id); err != nil || v.State != "pending" {
		t.Fatal("预算不足仍派发了任务", err)
	}
	if v, err := f.s.DecideBotRelay(f.ctx, source.ID, id, domain.HandoffDecision{Action: "dismiss"}, key("cancel")); err != nil || v.State != "dismissed" {
		t.Fatal("明确拒绝后不能取消原申请", err)
	}
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 1 {
		t.Fatal("产生了收件会话", err)
	}
	db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var turns, charges, steps int
	if err = db.QueryRow(`SELECT (SELECT count(*) FROM direct_turns),(SELECT count(*) FROM budget_charges),(SELECT count(*) FROM bot_relay_steps)`).Scan(&turns, &charges, &steps); err != nil {
		t.Fatal(err)
	}
	if turns != 1 || charges != 1 || steps != 0 || f.executor.(*directTestDriver).pid.Load() != 1 || len(f.p.runs) != 0 {
		t.Fatal("除对照私聊外出现额外派发、执行或计费", turns, charges, steps)
	}
}

func TestBotRelayUnsplitRecipient(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	c, peer := textRelayChat(t, f)
	saveLookupBot(t, f, "", "小王", "负责写稿", "writer")
	for _, task := range []string{"查数据并让小王写稿", "查数据然后请小王写稿", "查数据后由小王写稿", "查数据并派给小王写稿"} {
		msg, err := f.s.SendDirectMessage(f.ctx, c.ID, domain.DirectMessageInput{Content: "按职责分工，小圆：" + task, LocalInput: true}, key(task))
		if !errors.Is(err, domain.Invalid) {
			t.Errorf("未拆开的第二位收件人得到申请 %s %s %v", task, msg.Message.ID, err)
		}
	}
	if page, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{}); err != nil || len(page.Items) != 0 {
		t.Errorf("多余的申请或消息 %d %v", len(page.Items), err)
	}
	item := localHandoff(t, f, c.ID, "按职责分工，小圆：核对小王的旧稿", "object")
	v, err := f.s.BotRelay(f.ctx, c.ID, item.ID)
	if err != nil || v.Blocked || v.State != "pending" || len(v.Steps) != 1 || v.Steps[0].RecipientID != peer || v.Steps[0].Content != "核对小王的旧稿" {
		t.Fatal("普通宾语影响了明确点名", err)
	}
	assertLookupIdle(t, f)
}
