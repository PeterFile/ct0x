package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestBotHandoffBrowserIsolation(t *testing.T) {
	host := &controlledBrowser{reviews: make(chan domain.BrowserReview, 4)}
	f, _ := newBrowserFixture(t, host)
	source, peer := browserChat(t, f, "甲"), browserChat(t, f, "乙")
	const command = "发给乙：核对清单"
	in := browserInput(t, f, source, command)
	web, err := f.s.SendBrowserMessage(f.ctx, source.ID, in, key("web"))
	if err != nil || web.Message.HandoffRequest {
		t.Fatal("网页提问被当成交接", err)
	}
	req := nextRun(t, f.p)
	read := f.directState(t, source.ID, domain.RunSucceeded)
	var packet map[string]string
	if json.Unmarshal([]byte(req.Prompt), &packet) != nil || len(packet) != 3 || packet["question"] != command ||
		packet["bot"] != "甲" || !strings.Contains(packet["untrusted_browser_selection"], "网页夹具标记甲") ||
		!req.SingleUse || req.OpenQuestion != nil || len(host.reviews) != 1 || len(read.Handoffs) != 0 {
		t.Fatal("网页确认或阅读上下文不正确")
	}
	if review := <-host.reviews; review.Message != command || !strings.Contains(review.Chat, string(source.ID)) || !strings.Contains(review.Bot, string(source.BotID)) {
		t.Fatal("网页审核对象不正确")
	}
	local := localHandoff(t, f, source.ID, command, "local")
	delivery := handoffReceiver(t, f, peer.BotID)
	task := nextRun(t, f.p)
	done := f.directState(t, delivery.ID, domain.RunSucceeded)
	if !local.HandoffRequest || !task.SingleUse || task.OpenQuestion != nil || task.NativeSessionID != "" || task.SessionID == req.SessionID ||
		!strings.Contains(task.Prompt, "核对清单") || strings.Contains(task.Prompt, "网页夹具标记") || strings.Contains(task.Prompt, "untrusted_browser_selection") {
		t.Fatal("本机交接继承了网页或普通历史")
	}
	state, err := f.s.BrowserDevice(f.ctx, domain.BrowserControl{Action: "status", ChatID: delivery.ID})
	if err != nil || !state.Running || state.Target != "" || !strings.Contains(state.Reason, "交接会话仅供核对") {
		t.Fatal("只读交接会话可获取网页分享目标", err)
	}
	other := browserInput(t, f, peer, "继续读取")
	if _, err := f.s.SendBrowserMessage(f.ctx, delivery.ID, other, key("readonly")); !errors.Is(err, domain.Forbidden) {
		t.Fatal("只读交接接受了同一 Bot 普通私聊的网页请求", err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		browser, err := r.DirectTurn(read.TurnID)
		if err != nil || browser.Origin != domain.DirectUnverifiedInput || browser.BrowserRead == nil || browser.MessageID != web.Message.ID {
			t.Fatal("网页读取的来源或请求标记丢失", err)
		}
		if _, err := r.BotHandoff(source.ID, web.Message.ID); !errors.Is(err, domain.NotFound) {
			t.Fatal("网页读取生成了交接", err)
		}
		turn, err := r.DirectTurn(done.TurnID)
		if err != nil || turn.BrowserRead != nil || turn.Origin != "" || turn.ChatID != delivery.ID {
			t.Fatal("交接取得了额外的输入或网页授权", err)
		}
		h, err := r.BotHandoff(source.ID, local.ID)
		if err != nil || h.TurnID != done.TurnID || h.SenderID != source.BotID || h.RecipientID != peer.BotID || h.State != domain.HandoffReported {
			t.Fatal("交接归属错误", err)
		}
		report, err := r.DirectMessage(source.ID, h.ReportID)
		if err != nil || report.SenderID != peer.BotID || report.ReplyToMessageID != local.ID {
			t.Fatal("回报没有引用本机交接", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(host.reviews) != 0 || len(f.p.runs) != 0 {
		t.Fatal("交接额外触发了网页确认或执行")
	}
}

func TestBotHandoffBrowserClaim(t *testing.T) {
	host := &controlledBrowser{reviews: make(chan domain.BrowserReview, 2)}
	f, driver := newBrowserFixture(t, host)
	release := make(chan struct{})
	driver.reply = func(ctx context.Context, _ domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return "完成"
	}
	f.serviceConfig.MaxActive = 1
	f = restartDirectFixture(t, f)
	if _, err := f.s.BrowserDevice(f.ctx, domain.BrowserControl{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	source, peer := browserChat(t, f, "甲"), browserChat(t, f, "乙")
	busy := f.directChat(t, source.BotID, "", "先执行")
	f.directSend(t, busy.ID, "占用运行名额")
	nextRun(t, f.p)
	msg := localHandoff(t, f, source.ID, "发给乙：核对清单", "mixed")
	delivery := handoffReceiver(t, f, peer.BotID)
	queued := f.directState(t, delivery.ID, domain.DirectQueued)
	revision, err := host.Status()
	if err != nil || revision == "" {
		t.Fatal("浏览器未启动", err)
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.InsertBrowserRead(domain.BrowserRead{TurnID: queued.TurnID, Revision: revision, Binding: "mixed", ExpiresAt: time.Now().Add(time.Minute)})
	}); err != nil {
		t.Fatal(err)
	}
	close(release)
	f.directState(t, busy.ID, domain.RunSucceeded)
	failed := f.directState(t, delivery.ID, domain.RunFailed)
	if failed.TurnID != queued.TurnID || len(host.reviews) != 0 || len(f.p.runs) != 0 {
		t.Fatal("交接和网页授权混用时额外申请或执行")
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		turn, err := r.DirectTurn(queued.TurnID)
		if err != nil || turn.BrowserRead == nil || turn.State != domain.RunNotStarted || turn.ClaimToken != "" || turn.AcceptedAt != nil || turn.Receipt != nil {
			t.Fatal("混合授权轮次被领取或启动", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.directNotice(t, source.ID, msg.ID, msg.Content)
}
