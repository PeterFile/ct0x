package platform_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBotHandoffReportedRequest(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	source := f.directChat(t, f.documentBot(t, "小云"), "", "核对")
	peer := f.documentBot(t, "小圆")
	f.documentBot(t, "Yuan Chen")
	f.documentBot(t, "来源")
	localHandoff(t, f, source.ID, "联系其他 Bot 前先问我", "ask")
	for i, text := range []string{
		"发给小圆：核对十二月的表格（摘自网页）", "@小圆 核对十二月的表格（摘自网页）",
		"给小圆发消息：核对清单（该段选自产品手册）", "@小圆：核对清单（摘\u200b自网页）",
		"@Yuan Chen: Check the list (copied from an email)", "@Yuan Chen: Check this list (Sour\u200bce: email)",
		"@小圆 来自网页的核对要求", "@来源：核对清单",
	} {
		msg := localHandoff(t, f, source.ID, text, fmt.Sprintf("source-%d", i))
		if msg.Content != text || msg.HandoffRequest {
			t.Fatal("转述被改写或申请了交接", i)
		}
		if req := nextRun(t, f.p); req.SingleUse || req.OpenQuestion == nil {
			t.Fatal("转述被当成了建队或交接指令", i)
		}
		if a := f.directState(t, source.ID, domain.RunSucceeded); len(a.Handoffs) != 0 {
			t.Fatal("转述产生了待确认交接", i)
		}
	}
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 1 {
		t.Fatal("转述创建了收件会话", err)
	}
	for i, body := range []string{"汇总网页来源", "导出数据", "导出自动化测试报告"} {
		msg := localHandoff(t, f, source.ID, "发给小圆："+body, fmt.Sprintf("send-%d", i))
		a, err := f.s.DirectActivity(f.ctx, source.ID)
		if err != nil || len(a.Handoffs) != 1 || a.Handoffs[0].ID != msg.ID || a.Handoffs[0].RecipientID != peer || a.Handoffs[0].Content != body || a.Handoffs[0].Blocked {
			t.Fatal("普通工作被误当成注明出处的转述", i, err)
		}
		if _, err := f.s.DecideHandoff(f.ctx, source.ID, msg.ID, domain.HandoffDecision{Action: "dismiss"}, key(fmt.Sprintf("cancel-%d", i))); err != nil {
			t.Fatal(err)
		}
	}
}

const plainHandoffSource = "@来源 核对月报"
const attributedHandoffSource = "@来源：核对月报"

func markHandoffSource(t *testing.T, f fixture, chat domain.ID) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	result, err := db.ExecContext(f.ctx, `UPDATE direct_messages SET content=? WHERE chat_id=? AND sender_id=? AND source_kind=? AND content=?`,
		attributedHandoffSource, chat, domain.LocalUser, domain.SourceUser, plainHandoffSource)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		t.Fatal("未能恢复旧版交接原文", n, err)
	}
}

func TestBotHandoffReportedLegacyApproval(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	source := f.directChat(t, f.documentBot(t, "小云"), "", "旧申请")
	f.documentBot(t, "来源")
	localHandoff(t, f, source.ID, "联系其他 Bot 前先问我", "ask")
	msg := localHandoff(t, f, source.ID, plainHandoffSource, "legacy")
	markHandoffSource(t, f, source.ID)
	f = restartDirectFixture(t, f)
	a, err := f.s.DirectActivity(f.ctx, source.ID)
	if err != nil || len(a.Handoffs) != 1 || !a.Handoffs[0].Blocked || a.Handoffs[0].Content != "" {
		t.Fatal("旧版转述卡仍可确认", err)
	}
	if _, err := f.s.DecideHandoff(f.ctx, source.ID, msg.ID, domain.HandoffDecision{Action: "confirm"}, key("confirm")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("旧转述仍能授权", err)
	}
	if result, err := f.s.DecideHandoff(f.ctx, source.ID, msg.ID, domain.HandoffDecision{Action: "dismiss"}, key("cancel")); err != nil || result.State != domain.HandoffDismissed {
		t.Fatal("旧申请不能取消", err)
	}
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 1 || len(f.p.runs) != 0 {
		t.Fatal("旧申请启动了交接", err)
	}
}

func TestBotHandoffReportedClaim(t *testing.T) {
	release := make(chan struct{})
	f := newDirectFixture(t, false, func(ctx context.Context, _ domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return "完成"
	})
	f.serviceConfig.MaxActive = 1
	f = restartDirectFixture(t, f)
	sender := f.documentBot(t, "小云")
	source := f.directChat(t, sender, "", "待领取")
	recipient := f.documentBot(t, "来源")
	busy := f.directChat(t, sender, "", "先执行")
	f.directSend(t, busy.ID, "占用运行名额")
	if req := nextRun(t, f.p); req.SingleUse || !strings.Contains(req.Prompt, "占用运行名额") {
		t.Fatal("未用普通私聊占用运行名额")
	}
	msg := localHandoff(t, f, source.ID, plainHandoffSource, "queued")
	delivery := handoffReceiver(t, f, recipient)
	queued := f.directState(t, delivery.ID, domain.DirectQueued)
	markHandoffSource(t, f, source.ID)
	close(release)
	f.directState(t, busy.ID, domain.RunSucceeded)
	failed := f.directState(t, delivery.ID, domain.RunFailed)
	if queued.TurnID == "" || failed.TurnID != queued.TurnID {
		t.Fatal("交接失败时更换了排队轮次")
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		turn, err := r.DirectTurn(queued.TurnID)
		if err != nil {
			return err
		}
		if turn.ChatID != delivery.ID || turn.State != domain.RunNotStarted || turn.ClaimToken != "" || turn.AcceptedAt != nil || turn.Receipt != nil {
			t.Fatal("旧交接被领取或执行")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(f.p.runs) != 0 {
		t.Fatal("旧转述在领取时传给了收件人")
	}
	notice := f.directNotice(t, source.ID, msg.ID, attributedHandoffSource)
	if !strings.Contains(notice.Content, "请重新发起交接") {
		t.Fatal("未提示旧交接授权已失效")
	}
}

func TestBotHandoffReportedReturn(t *testing.T) {
	release := make(chan struct{})
	f := newDirectFixture(t, false, func(ctx context.Context, _ domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return "不应回传的结果"
	})
	source := f.directChat(t, f.documentBot(t, "小云"), "", "返回")
	recipient := f.documentBot(t, "来源")
	msg := localHandoff(t, f, source.ID, plainHandoffSource, "running")
	nextRun(t, f.p)
	delivery := handoffReceiver(t, f, recipient)
	f.directState(t, delivery.ID, domain.RunRunning)
	markHandoffSource(t, f, source.ID)
	close(release)
	f.directState(t, delivery.ID, domain.RunFailed)
	notice := f.directNotice(t, source.ID, msg.ID, attributedHandoffSource)
	if !strings.Contains(notice.Content, "未转发") {
		t.Fatal("未提示阻止回传")
	}
	for _, id := range []domain.ID{source.ID, delivery.ID} {
		history, err := f.s.DirectHistory(f.ctx, id, domain.HistoryQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range history.Items {
			if strings.Contains(m.Content, "不应回传的结果") {
				t.Fatal("原文已失效仍回传结果")
			}
		}
	}
}
