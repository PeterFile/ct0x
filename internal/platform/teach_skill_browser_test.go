package platform_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestTeachSkillBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_TEACH_SKILL_E2E") != "1" {
		t.Skip("设置 AW_RUN_TEACH_SKILL_E2E=1 检查已交付任务示教和跨 Bot 复用")
	}
	f := newFixture(t)
	owner := f.member(t, "核对员", domain.Permanent)
	task := openSubarea(t, f, "核对月末发票", owner.ID)
	var bots []domain.ID
	for _, name := range []string{"月结", "复核"} {
		bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: name, Role: "核对票据", ProviderID: "test"}, key(name))
		if err != nil {
			t.Fatal(err)
		}
		bots = append(bots, bot.ID)
	}
	f.p.run = func(_ context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		result := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, Text: "内部回执只在本次任务显示。"}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return result, err
		}
		for _, state := range []domain.LiveToolState{domain.LiveToolRunning, domain.LiveToolSucceeded} {
			tool := domain.ProviderToolActivity{Key: "review-input", Kind: domain.LiveRead, State: state,
				LiveToolDetails: domain.LiveToolDetails{Name: "read", Detail: "内部路径仅限本次任务"}}
			if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Tool: &tool, Phase: domain.LiveWorking}}); err != nil {
				return result, err
			}
		}
		finished := time.Now().UTC()
		result.FinishedAt = &finished
		return result, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	nextRun(t, f.p)
	runChatBrowser(t, f.s, os.Getenv("AW_TEACH_SKILL_EVIDENCE"), "teach-skill")
	done, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || done.Status != domain.TaskCompleted {
		t.Fatalf("示教的任务未完成 %v", err)
	}
	var shared domain.SkillSnapshot
	for _, botID := range bots {
		bot, err := f.s.Bot(f.ctx, botID)
		if err != nil || len(bot.Skills) != 1 {
			t.Fatalf("没有绑定技能 %v", err)
		}
		snapshot, err := f.s.Skill(f.ctx, domain.Scope{}, domain.ID(bot.Skills[0]))
		if err != nil || snapshot.Source != domain.UserSkill || snapshot.Name != "invoice-check" ||
			snapshot.ProjectID != "" || snapshot.ChannelID != "" || shared.ID != "" && shared.ID != snapshot.ID ||
			strings.Contains(snapshot.Content, "内部") || !strings.Contains(snapshot.Content, "核对发票金额") ||
			!strings.Contains(snapshot.Content, "扣除退款") || !strings.Contains(snapshot.Content, "对照银行流水") ||
			!strings.Contains(snapshot.Content, "发送前先确认") {
			t.Fatalf("工作区技能的版本或正文不符合示教内容 %v", err)
		}
		shared = snapshot
		scope := f.fixtureChannel(t, bot.Name, "join-"+bot.Name)
		member, err := f.s.SaveMember(f.ctx, scope, "", domain.MemberInput{BotID: bot.ID}, key("member-"+bot.Name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.s.SendMessage(f.ctx, scope, domain.MessageInput{Content: "检查发票", RecipientMemberIDs: []domain.ID{member.ID}}, key("use-"+bot.Name)); err != nil {
			t.Fatal(err)
		}
		var prompt struct {
			Skills []domain.ID `json:"skill_snapshot_ids"`
		}
		if err = json.Unmarshal([]byte(nextRun(t, f.p).Prompt), &prompt); err != nil || len(prompt.Skills) != 1 || prompt.Skills[0] != shared.ID {
			t.Fatalf("Bot 运行未绑定用户选择的技能版本 %v", err)
		}
	}
}
