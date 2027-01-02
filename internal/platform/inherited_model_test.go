package platform_test

import (
	"context"
	"errors"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBotInheritsModelWithExplicitThinking(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	probe := func(resolved domain.ConnectionModel, models ...domain.ProviderModel) {
		t.Helper()
		driver := f.executor.(*directTestDriver)
		driver.status.Models = models
		driver.status.Connection.ResolvedModel = resolved
		if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	first := domain.ProviderModel{ID: "magpie/mac/group/deepseek", IsDefault: true, ThinkingLevels: []string{"low", "high", "max"}}
	second := domain.ProviderModel{ID: "magpie/mac/group/second", ThinkingLevels: []string{"max"}}
	resolved := domain.ConnectionModel{Provider: "magpie", Model: "mac/group/second"}
	probe(domain.ConnectionModel{}, second, first)
	model, level := "", "max"
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "小叶", Role: "编辑", ProviderID: "test", Model: &model, ThinkingLevel: &level, GreetingLocale: "zh-CN"}, key("create"))
	if err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		f.directState(t, bot.PrimaryChatID, domain.RunSucceeded)
		if req := nextRun(t, f.p); req.Model != "" || req.ThinkingLevel != "max" {
			t.Fatalf("执行改写了模型 %q 或等级 %q", req.Model, req.ThinkingLevel)
		}
	}
	check()
	reopenFixture(t, &f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	probe(resolved, second)
	f.directSend(t, bot.PrimaryChatID, "换模型后继续")
	check()
	limited := domain.ProviderModel{ID: "limited", IsDefault: true, ThinkingLevels: []string{"low"}}
	hidden := first
	hidden.IsHidden = true
	for _, tc := range []struct {
		name     string
		resolved domain.ConnectionModel
		models   []domain.ProviderModel
	}{
		{"unsupported", domain.ConnectionModel{}, []domain.ProviderModel{second, limited}},
		{"missing", domain.ConnectionModel{}, []domain.ProviderModel{second}},
		{"hidden", domain.ConnectionModel{}, []domain.ProviderModel{hidden}},
		{"ambiguous", domain.ConnectionModel{}, []domain.ProviderModel{first, limited}},
		{"conflict", resolved, []domain.ProviderModel{first, second}},
	} {
		probe(tc.resolved, tc.models...)
		_, err := f.s.SendDirectMessage(f.ctx, bot.PrimaryChatID, domain.DirectMessageInput{Content: "测试"}, key(tc.name))
		if !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("%s 应在启动前被拒绝，收到 %v", tc.name, err)
		}
	}
	saved, err := f.s.Bot(f.ctx, bot.ID)
	if err != nil || saved.Model != "" || saved.ThinkingLevel != "max" || len(f.p.runs) != 0 {
		t.Fatal("默认模型变化后改写了已有 Bot 配置或发起了不受支持的执行", err)
	}
}

func TestChannelRechecksDefaultModelThinking(t *testing.T) {
	driver := &statusTestProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 2)}}
	driver.compact = func(context.Context) (domain.CompactionReceipt, error) {
		t.Error("不支持指定等级时仍调用了原生压缩")
		return domain.CompactionReceipt{State: domain.CompactionCompleted, NativeSessionID: "native"}, nil
	}
	f, _, _ := newProviderStatusService(t, driver)
	probe := func(models ...domain.ProviderModel) {
		t.Helper()
		status := installedProvider
		status.Models = models
		driver.selected.Store(status)
		if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	probe(domain.ProviderModel{ID: "first", IsDefault: true, ThinkingLevels: []string{"high"}})
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "编辑", ProviderID: "test", ThinkingLevel: "high"}, key("member"))
	if err != nil {
		t.Fatal(err)
	}
	input := domain.MessageInput{Content: "请核对", RecipientMemberIDs: []domain.ID{member.ID}}
	f.message(t, input, key("start"))
	req := nextRun(t, f.p)
	if req.Model != "" || req.ThinkingLevel != "high" {
		t.Fatalf("实际请求错误：模型 %q，等级 %q", req.Model, req.ThinkingLevel)
	}
	waitProviderRun(t, f, member.ID, domain.RunSucceeded)
	probe(domain.ProviderModel{ID: "second", IsDefault: true, ThinkingLevels: []string{"low"}})
	if _, err := f.s.CompactSession(f.ctx, f.scope, req.SessionID, key("compact")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		page, err := f.s.Sessions(f.ctx, f.scope, domain.PageQuery{})
		return err == nil && len(page.Items) == 1 && page.Items[0].CompactionState != domain.CompactionRequested
	})
	blocked := func(label string) {
		t.Helper()
		msg := f.message(t, input, key(label))
		waitFor(t, func() bool {
			runs, err := f.s.AgentRuns(f.ctx, f.scope, member.ID, domain.PageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			if len(f.p.runs) > 0 {
				t.Fatalf("%s 未核实默认模型支持 high，频道仍发起了执行", label)
			}
			return len(runs.Items) > 0 && runs.Items[0].Trigger != nil && runs.Items[0].Trigger.ID == msg.Message.ID &&
				runs.Items[0].State == domain.RunNotStarted && runs.Items[0].Reason != ""
		})
	}
	blocked("unsupported")
	probe()
	blocked("missing")
}
