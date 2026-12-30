package browserdevice

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

type desktopProbe struct {
	domain.Provider
	status   domain.ProviderStatus
	active   atomic.Bool
	received chan domain.RunRequest
}

func (d *desktopProbe) Probe(context.Context) ([]domain.ProviderStatus, error) {
	return []domain.ProviderStatus{d.status}, nil
}
func (*desktopProbe) GatesLaunch(provider string) bool { return provider == "controlled" }
func (*desktopProbe) LaunchBootID() (string, error)    { return "test-boot", nil }
func (d *desktopProbe) Inspect(context.Context, string, domain.ProcessIdentity) (domain.ProcessState, error) {
	if d.active.Load() {
		return domain.ProcessMatching, nil
	}
	return domain.ProcessAbsent, nil
}
func (*desktopProbe) BrowserBinding(context.Context, domain.RunRequest) (domain.BrowserBinding, error) {
	return domain.BrowserBinding{Key: "controlled", Provider: "受控回环"}, nil
}
func (d *desktopProbe) RunBrowser(ctx context.Context, req domain.RunRequest, key string, dispatch domain.BrowserDispatch, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	r := domain.ExecutionReceipt{State: domain.RunNotStarted, Process: domain.ProcessIdentity{PID: 500, PGID: 500, BootID: "test-boot", StartedAt: "controlled"}, BoundaryEnforcement: domain.BoundaryEnforced}
	if key != "controlled" || req.NativeSessionID != "" || !req.SingleUse || req.MCPURL != "" || req.OpenQuestion != nil || strings.Contains(req.Prompt, "模拟库存") {
		return r, domain.Forbidden
	}
	d.active.Store(true)
	defer d.active.Store(false)
	if err := emit(domain.ProviderEvent{Selection: d.status.Selection(), Process: &r.Process}); err != nil {
		return r, err
	}
	if err := dispatch(ctx, func() bool { return true }, func(prompt string, permit domain.BrowserPermit) error {
		return permit(func() error { req.Prompt = prompt; d.received <- req; return nil })
	}); err != nil {
		return r, err
	}
	at := time.Now().UTC()
	if err := emit(domain.ProviderEvent{Selection: d.status.Selection(), AcceptedAt: &at}); err != nil {
		return r, err
	}
	r.AcceptedAt, r.FinishedAt, r.State, r.Text = &at, &at, domain.RunSucceeded, "已核对"
	r.Provider = &domain.ProviderRunEvidence{Selection: d.status.Selection(), Outcome: domain.ModelResponse, ObservedAt: at}
	return r, nil
}

type workspaceFixture struct {
	service *platform.Service
	driver  *desktopProbe
}

func (p testPage) workspace(h *Host, dir string) workspaceFixture {
	t := p.t
	db, err := store.Open(filepath.Join(dir, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	driver := &desktopProbe{status: domain.ProviderStatus{
		DriverSpec: domain.DriverSpec{ID: "controlled", DisplayName: "受控模型", Transport: "test", Capabilities: domain.DriverCapabilities{Direct: true, GatedLaunch: true, Workspace: true}},
		Path:       "/controlled", Version: "1", ExecutableIdentity: "controlled", Install: domain.InstallPresent, Account: domain.AccountNotRequired, BoundaryEnforcement: domain.BoundaryEnforced, CheckedAt: time.Now().UTC(),
	}, received: make(chan domain.RunRequest, 4)}
	service, err := platform.New(platform.Config{DataDir: dir, Browser: h}, db, driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	if err := service.Start(p.ctx); err != nil {
		t.Fatal(err)
	}
	return workspaceFixture{service, driver}
}

func (w workspaceFixture) read(t *testing.T, p testPage, h *Host, name, want string) {
	t.Helper()
	key := func(prefix string) domain.Mutation {
		return domain.Mutation{Key: prefix + name, PayloadSHA256: strings.Repeat("a", 64)}
	}
	model := "controlled"
	bot, err := w.service.SaveBot(p.ctx, "", domain.BotInput{Name: name, Role: "校对", ProviderID: model, Model: &model}, key("bot"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := w.service.CreateDirectChat(p.ctx, domain.DirectChatInput{BotID: bot.ID, Title: name + "的库存"}, key("chat"))
	if err != nil {
		t.Fatal(err)
	}
	state, err := w.service.BrowserDevice(p.ctx, domain.BrowserControl{Action: "status", ChatID: c.ID})
	if err != nil || state.Target == "" {
		t.Fatal("cannot share:", state.Reason, err)
	}
	question := name + "的请求"
	_, err = p.confirm(h, name+" · "+string(bot.ID), "approve", func() (domain.BrowserApproval, error) {
		_, err := w.service.SendBrowserMessage(p.ctx, c.ID, domain.BrowserMessage{Content: question, Target: state.Target, BotID: c.BotID}, key("send"))
		if err != nil {
			return domain.BrowserApproval{}, err
		}
		for {
			activity, err := w.service.DirectActivity(p.ctx, c.ID)
			if err != nil {
				return domain.BrowserApproval{}, err
			}
			switch activity.State {
			case domain.RunSucceeded:
				return domain.BrowserApproval{}, nil
			case domain.RunFailed, domain.RunAborted, domain.RunUnknown:
				return domain.BrowserApproval{}, errors.New(activity.Reason)
			}
			select {
			case <-p.ctx.Done():
				return domain.BrowserApproval{}, p.ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
		}
	})
	if err != nil {
		t.Fatal("direct browser delivery", err)
	}
	select {
	case delivered := <-w.driver.received:
		var input struct {
			Text          string `json:"untrusted_browser_selection"`
			Bot, Question string
		}
		if json.Unmarshal([]byte(delivered.Prompt), &input) != nil || input.Text != want || input.Question != question || input.Bot != name || name == "乙" && strings.Contains(delivered.Prompt, "甲的请求") {
			t.Fatal("incorrect selection or chat")
		}
	default:
		t.Fatal("missing delivery")
	}
	history, err := w.service.DirectHistory(p.ctx, c.ID, domain.HistoryQuery{})
	raw, _ := json.Marshal(history)
	if err != nil || len(history.Items) != 2 || strings.Contains(string(raw), "模拟库存") || len(w.driver.received) != 0 {
		t.Fatal("private text retained or duplicate delivery", err)
	}
	t.Log("本机 Bot " + name + " 仅收到已核对的当前选区，私聊中未保存选区原文")
}
