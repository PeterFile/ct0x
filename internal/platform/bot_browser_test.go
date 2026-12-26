package platform_test

import (
	"encoding/json"
	"os"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBotBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_BOT_E2E") != "1" {
		t.Skip("设置 AW_RUN_BOT_E2E=1 检查 Bot 跨频道复用与历史消息")
	}
	f := newFixture(t)
	review := f.fixtureChannel(t, "复审", "review channel")
	if _, err := f.s.SaveProfile(f.ctx, "", domain.ProfileInput{
		Name: "资料校对", Role: "核对原文和页码", ProviderID: "test", Model: "proofread", Skills: []string{"review"},
	}, key("proofreader profile")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_BOT_EVIDENCE"), "bot")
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
