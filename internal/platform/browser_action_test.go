package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

const webTeamCommand = "帮我创建两个 Bot，一个做市场调研，一个负责文案"

type teamReadDriver struct{ *browserTestDriver }

func (d teamReadDriver) RunBrowser(ctx context.Context, req domain.RunRequest, binding string, dispatch domain.BrowserDispatch, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	r, err := d.browserTestDriver.RunBrowser(ctx, req, binding, dispatch, event)
	if err != nil || r.State != domain.RunSucceeded {
		return r, err
	}
	r.Text = teamResponse
	switch req.Prompt {
	case "网页终态有工具":
		r.Tools = []domain.LiveToolActivity{{Kind: domain.LiveRead, State: domain.LiveToolSucceeded}}
	case "网页终态工具记录裁剪":
		r.ToolsCropped = true
	case "网页返回原生会话":
		r.NativeSessionID = "forbidden-session"
	case "网页出现流式工具":
		_ = event(domain.ProviderEvent{Activity: &domain.ProviderActivity{Tool: &domain.ProviderToolActivity{Key: "read", Kind: domain.LiveRead, State: domain.LiveToolSucceeded}}})
	}
	return r, nil
}

func browserTeamFixture(t *testing.T) (fixture, domain.DirectChat, *controlledBrowser) {
	t.Helper()
	h := &controlledBrowser{reviews: make(chan domain.BrowserReview, 16)}
	f, d := newBrowserFixture(t, h)
	d.reply = func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if strings.Contains(req.SystemPrompt, "dr eggbot") {
			return teamResponse
		}
		if strings.Contains(req.SystemPrompt, "create_team") {
			return `{"reply":"报表已完成。","proposal":{"kind":"create_team","bots":[{"name":"报表专员","role":"整理营业报表"}]}}`
		}
		return "普通任务完成。"
	}
	f.executor = teamReadDriver{d}
	f = restartDirectFixture(t, f)
	if _, err := f.s.BrowserDevice(f.ctx, domain.BrowserControl{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	return f, browserChat(t, f, "甲"), h
}

func TestBrowserReadDoesNotAuthorizeTeam(t *testing.T) {
	f, c, h := browserTeamFixture(t)
	for _, question := range []string{webTeamCommand, "dr eggbot，规划产品团队", "整理昨天的营业报表"} {
		in := browserInput(t, f, c, question)
		sent, err := f.s.SendBrowserMessage(f.ctx, c.ID, in, key("read-"+question))
		if err != nil {
			t.Fatal(err)
		}
		req := nextRun(t, f.p)
		a := f.directState(t, c.ID, domain.RunSucceeded)
		var packet map[string]string
		if json.Unmarshal([]byte(req.Prompt), &packet) != nil || len(packet) != 3 || packet["question"] != question || packet["bot"] != "甲" || !strings.Contains(packet["untrusted_browser_selection"], "创建团队并派工") {
			t.Fatal("网页阅读带入原聊天、建队或名册上下文")
		}
		if !req.SingleUse || req.OpenQuestion != nil || req.NativeSessionID != "" || req.MCPToken != "" || strings.Contains(req.SystemPrompt, "create_team") || strings.Contains(req.SystemPrompt, "dr eggbot") {
			t.Fatal("网页阅读获得工具、原生会话或建队能力")
		}
		if _, err = f.s.DirectTeamPlan(f.ctx, c.ID, a.MessageID); !errors.Is(err, domain.NotFound) {
			t.Fatal("网页回执变为建队计划", err)
		}
		if err = f.db.View(f.ctx, func(r domain.Reader) error {
			turn, err := r.DirectTurn(a.TurnID)
			if err != nil {
				return err
			}
			if turn.Origin != domain.DirectUnverifiedInput || turn.BrowserRead == nil || turn.BrowserRead.TurnID != turn.ID || turn.Receipt == nil || turn.Receipt.Usage == nil || turn.Receipt.Provider == nil || turn.Receipt.Provider.Trust != domain.OSKernelSandbox {
				t.Fatal("网页来源或实际消费、隔离证据丢失")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		duplicate, err := f.s.SendBrowserMessage(f.ctx, c.ID, in, key("read-"+question))
		if err != nil || duplicate.Message.ID != sent.Message.ID || len(h.reviews) != 1 || len(f.p.runs) != 0 {
			t.Fatal("未保留原回执或重复请求网页", err)
		}
		<-h.reviews
		teamBotCount(t, f, 1)
	}
	for i, period := range []string{"上周", "本周", "今天"} {
		sendTeamRequest(t, f, c.ID, "整理"+period+"的营业报表")
		req := nextRun(t, f.p)
		a := f.directState(t, c.ID, domain.RunSucceeded)
		plan, err := f.s.DirectTeamPlan(f.ctx, c.ID, a.MessageID)
		if req.OpenQuestion == nil || strings.Contains(req.Prompt, webTeamCommand) || strings.Contains(req.Prompt, "昨天") || strings.Contains(req.Prompt, "网页夹具标记") || strings.Contains(req.Prompt, "create_team") {
			t.Fatal("网页历史进入普通聊天，或普通任务丢失提问能力")
		}
		if i < 2 && (req.SingleUse || !errors.Is(err, domain.NotFound)) || i == 0 && req.NativeSessionID != "" {
			t.Fatal("网页被计入普通工作或延用原会话")
		}
		if i == 2 && (err != nil || !req.SingleUse || plan.State != domain.DirectTeamPending || len(plan.Bots) != 1 || plan.Bots[0].Name != "报表专员") {
			t.Fatal("第三次正常工作没有给出独立建议", err)
		}
	}
	teamBotCount(t, f, 1)
	sendTeamRequest(t, f, c.ID, webTeamCommand)
	f.directState(t, c.ID, domain.RunSucceeded)
	teamBotCount(t, f, 3)
}

func TestBrowserReadRejectsToolsAndNativeSessions(t *testing.T) {
	for _, question := range []string{"网页终态有工具", "网页终态工具记录裁剪", "网页返回原生会话", "网页出现流式工具"} {
		t.Run(question, func(t *testing.T) {
			f, c, h := browserTeamFixture(t)
			in := browserInput(t, f, c, question)
			out, err := f.s.SendBrowserMessage(f.ctx, c.ID, in, key("read"))
			if err != nil {
				t.Fatal(err)
			}
			nextRun(t, f.p)
			unknown := f.directState(t, c.ID, domain.RunUnknown)
			f = restartDirectFixture(t, f)
			prior, err := f.s.SendBrowserMessage(f.ctx, c.ID, in, key("read"))
			if err != nil || prior.Message.ID != out.Message.ID || len(f.p.runs) != 0 || len(h.reviews) != 1 {
				t.Fatal("未知网页读取被重放", err)
			}
			if _, err := f.s.SendDirectMessage(f.ctx, c.ID, domain.DirectMessageInput{Content: "创建一个 Bot", LocalInput: true}, key("blocked")); !errors.Is(err, domain.Conflict) {
				t.Fatal("未知网页结果未冻结后续建队", err)
			}
			after := f.directState(t, c.ID, domain.RunUnknown)
			if after.TurnID != unknown.TurnID || after.MessageID != "" {
				t.Fatal("未知网页结果生成可用回复或换了轮次")
			}
			teamBotCount(t, f, 1)
		})
	}
}
