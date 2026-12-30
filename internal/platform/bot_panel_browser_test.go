package platform_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestBotPanelBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_BOT_PANEL_E2E") != "1" {
		t.Skip("设置 AW_RUN_BOT_PANEL_E2E=1 验证私聊的 Bot 详情、计划和资料库")
	}
	f := newDirectFixture(t, false, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if strings.Contains(req.Prompt, "统计海棠园的品种") {
			return "海棠园本季新增了四个品种。"
		}
		return "已核对拍摄日期、苗木编号和监测点。向阳坡先开花，北坡落后两天。我会把同一片花圃的记录排在一起，便于你比较花期。"
	})
	skill, err := f.s.SaveSkill(f.ctx, domain.SkillInput{Name: "review-field-notes", Content: skillMarkdown("review-field-notes", "按花期复核记录")}, key("skill"))
	if err != nil {
		t.Fatal(err)
	}
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "林星", Role: "核对植物园的观测记录，整理每周的花期变化。", ProviderID: "test", Skills: []string{string(skill.ID)}}, key("bot"))
	if err != nil {
		t.Fatal(err)
	}
	chat := f.directChat(t, bot.ID, "", "花期周报")
	other := f.documentBot(t, "云杉")
	f.directChat(t, other, "", "园区地图")
	f.saveDocument(t, bot.ID, f.readDocument(t, bot.ID, domain.UserDocument), "用中文写周报。", "user")
	f.saveDocument(t, bot.ID, f.readDocument(t, bot.ID, domain.SoulDocument), "先核对监测点和日期。", "soul")
	private := true
	f.applyBotMemory(t, f.readBotMemory(t, bot.ID), domain.MemoryAction{Action: "save", Content: "海棠园每周三闭园。", Private: &private}, "memory")
	f.applyBotMemory(t, f.readBotMemory(t, other), domain.MemoryAction{Action: "save", Content: "园区地图每月更新。"}, "map")
	for i := 1; i <= 9; i++ {
		f.directSend(t, chat.ID, fmt.Sprintf("请核对第 %d 组花期记录。", i))
		f.directState(t, chat.ID, domain.RunSucceeded)
	}
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "花园档案", RootPath: t.TempDir()}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "园艺记录"}, key("channel"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	member := f.joinReferenceBot(t, bot.ID)
	plan := func(title string, target domain.ScheduleTarget, rule domain.ScheduleRule) domain.Schedule {
		p, err := f.s.CreateSchedule(f.ctx, domain.ScheduleInput{Title: title, Rule: rule, Target: target}, key(title))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	interval := domain.ScheduleRule{Kind: "interval", IntervalMinutes: 180}
	plan("频道简报", domain.ScheduleTarget{Kind: "channel", ProjectID: project.ID, ChannelID: channel.ID, MemberID: member.ID, Content: "向园艺组汇报"}, interval)
	paused := plan("整理旧记录", domain.ScheduleTarget{Kind: "memory", BotID: bot.ID, AllowDuplicateRemoval: true}, interval)
	if _, err := f.s.ChangeSchedule(f.ctx, paused.ID, domain.ScheduleAction{Action: "pause", Version: paused.Version}, key("pause")); err != nil {
		t.Fatal(err)
	}
	weekly := time.Now().UTC().AddDate(0, 0, 3).Weekday()
	review := plan("海棠园周报", domain.ScheduleTarget{Kind: "direct_chat", BotID: bot.ID, DirectChatID: chat.ID, Content: "统计海棠园的品种"},
		domain.ScheduleRule{Kind: "weekly", Time: "08:30", Timezone: "Asia/Tokyo", Weekdays: []int{int(weekly)}})

	runChatBrowser(t, f.s, os.Getenv("AW_BOT_PANEL_EVIDENCE"), "bot-panel")

	runs, err := f.s.ScheduleRuns(f.ctx, review.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 1 || runs.Items[0].State != domain.ScheduleSucceeded || runs.Items[0].Trigger != "manual" ||
		runs.Items[0].DirectChatID != chat.ID || runs.Items[0].MessageID == "" {
		t.Fatalf("试跑没有唯一、成功且可追溯的私聊回执，错误 %v", err)
	}
	list, err := f.s.BotSchedules(f.ctx, bot.ID, domain.PageQuery{})
	if err != nil || len(list.Items) != 4 {
		t.Fatalf("计划数 %d，错误 %v", len(list.Items), err)
	}
	for _, p := range list.Items {
		if p.ID == review.ID && (p.Title != "海棠园花期周报" || p.State != domain.ScheduleActive || p.Target != review.Target || p.Rule.Timezone != "Asia/Tokyo") {
			t.Error("编辑改变了原计划的目标、时区或状态")
		}
		if p.Title == "记录新花圃" && (p.Target.BotID != bot.ID || p.Target.DirectChatID != chat.ID || p.Target.Content != "核对新增监测点") {
			t.Error("创建计划没有绑定当前私聊")
		}
	}
}
