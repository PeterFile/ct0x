package platform_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBotBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_BOT_E2E") != "1" {
		t.Skip("设置 AW_RUN_BOT_E2E=1 检查 Bot 跨频道复用与历史消息")
	}
	f := newDirectFixture(t, false, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if req.MCPToken != "" {
			return "已收到"
		}
		var greeting struct{ Name, Role, Locale string }
		if err := json.Unmarshal([]byte(req.Prompt), &greeting); err != nil || greeting.Locale != "zh-CN" {
			t.Error("问候上下文不符", req.Prompt, err)
		}
		return "你好，我是" + greeting.Name + "，可以帮你" + greeting.Role + "。"
	})
	reopenFixture(t, &f)
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "测试"}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope.ProjectID = project.ID
	f.scope = f.fixtureChannel(t, "群", "channel")
	review := f.fixtureChannel(t, "复审", "review channel")
	if _, err := f.s.SaveProfile(f.ctx, "", domain.ProfileInput{
		Name: "资料校对", Role: "核对原文和页码", ProviderID: "test", Model: "proofread", Skills: []string{"review"},
	}, key("proofreader profile")); err != nil {
		t.Fatal(err)
	}
	f.startLegacyChannel(t)
	runChatBrowser(t, f.s, os.Getenv("AW_BOT_EVIDENCE"), "bot")
	for _, model := range []string{"proofread", "", "proofread"} {
		greeting := nextRun(t, f.p)
		if greeting.ProviderID != "test" || greeting.Model != model || !greeting.SingleUse || greeting.MCPToken != "" {
			t.Fatalf("问候未使用创建时的 Agent 和模型，得到 %s %s", greeting.ProviderID, greeting.Model)
		}
	}
	run := nextRun(t, f.p)
	var turn struct {
		Scope          domain.Scope `json:"scope"`
		Responsibility string       `json:"responsibility"`
	}
	if err := json.Unmarshal([]byte(run.Prompt), &turn); err != nil {
		t.Fatal(err)
	}
	if run.ProviderID != "test" || run.Model != "cross-check" || turn.Scope != review || turn.Responsibility != "复核引用日期" {
		t.Fatalf("运行器未收到复审频道的覆盖配置，得到 %s %s %+v", run.ProviderID, run.Model, turn)
	}
}
