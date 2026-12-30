package platform_test

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestSchedulesBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_SCHEDULES_E2E") != "1" {
		t.Skip("设置 AW_RUN_SCHEDULES_E2E=1 验证定时工作、死信、私聊结果和记忆撤销")
	}
	f := newDirectFixture(t, false, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		switch {
		case strings.Contains(req.Prompt, "核对海棠周报，补充本月趋势"):
			return "海棠周报已核对。"
		case strings.Contains(req.Prompt, "整理本月读书清单"):
			return "本月读书清单已分组。"
		default:
			t.Error("收到计划以外的私聊请求")
			return "请求不符"
		}
	})
	bot := f.documentBot(t, "林星")
	existing := f.directChat(t, bot, "", "周报讨论")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "报表项目", RootPath: t.TempDir()}, key("reports"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "汇总"}, key("reports-channel"))
	if err != nil {
		t.Fatal(err)
	}
	doc := f.readDocument(t, bot, domain.MemoryDocument)
	memory := f.writeMemoryFile(t, doc, "周报按自然周汇总。\n\n周报按自然周汇总。\n")
	expired := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	memory = f.applyBotMemory(t, memory, domain.MemoryAction{Action: "save", Content: "上季度的旧排班。", ExpiresAt: &expired}, "expired")
	before, err := os.ReadFile(doc.Path)
	if err != nil || len(memory.Items) != 3 {
		t.Fatalf("预置记忆失败，条目数 %d，读取错误 %v", len(memory.Items), err)
	}
	unavailable := f.documentBot(t, "备用助手")
	invalid := f.readDocument(t, unavailable, domain.MemoryDocument)
	if err := os.WriteFile(invalid.Path, []byte{0xff}, 0600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(5 * time.Second)
	failed, err := f.s.CreateSchedule(f.ctx, domain.ScheduleInput{
		Title: "待核对的记忆整理", Rule: domain.ScheduleRule{Kind: "once", At: &at},
		Target: domain.ScheduleTarget{Kind: "memory", BotID: unavailable, AllowDuplicateRemoval: true},
	}, key("unavailable"))
	if err != nil {
		t.Fatal(err)
	}
	waitForLaunchTest(t, func() bool {
		p, err := f.s.ScheduleFailures(f.ctx, "open", domain.PageQuery{})
		return err == nil && len(p.Items) == 1 && p.Items[0].Schedule.ID == failed.ID && p.Items[0].Schedule.State == domain.ScheduleAutoPaused
	})

	runChatBrowser(t, f.s, os.Getenv("AW_SCHEDULES_EVIDENCE"), "schedules")

	archived, err := f.s.ScheduleFailures(f.ctx, "archived", domain.PageQuery{})
	if err != nil || len(archived.Items) != 1 || archived.Items[0].Schedule.ID != failed.ID ||
		archived.Items[0].Schedule.State != domain.ScheduleAutoPaused || archived.Items[0].Run.MessageID != "" {
		t.Errorf("归档改变了计划或伪造了源消息，错误 %v", err)
	}
	history, err := f.s.History(f.ctx, domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}, domain.HistoryQuery{SourceKinds: []domain.SourceKind{domain.SourceUser}})
	if err != nil || len(history.Items) != 0 {
		t.Errorf("频道不应出现定时工作的消息，错误 %v", err)
	}
	after, err := os.ReadFile(doc.Path)
	restored := f.readBotMemory(t, bot)
	if err != nil || string(before) != string(after) || restored.CanUndo || !reflect.DeepEqual(restored.Items, memory.Items) {
		t.Errorf("撤销后未恢复记忆条目及原文，错误 %v", err)
	}
	plans, err := f.s.Schedules(f.ctx, domain.PageQuery{})
	if err != nil || len(plans.Items) != 4 || len(f.p.runs) != 3 {
		t.Fatalf("计划数 %d，私聊执行次数 %d，错误 %v", len(plans.Items), len(f.p.runs), err)
	}
	for _, plan := range plans.Items {
		if plan.ID == failed.ID {
			continue
		}
		runs, err := f.s.ScheduleRuns(f.ctx, plan.ID, domain.PageQuery{})
		if err != nil || len(runs.Items) == 0 {
			t.Fatalf("缺少执行历史，错误 %v", err)
		}
		for _, run := range runs.Items {
			if run.State != domain.ScheduleSucceeded || run.Trigger != "manual" {
				t.Errorf("意外的执行结果 %s，触发方式 %s", run.State, run.Trigger)
			}
		}
		first := runs.Items[0]
		switch plan.Target.Kind {
		case "memory":
			if len(runs.Items) != 1 || first.RemovedCount != 1 || first.MessageID != "" {
				t.Error("整理记忆没有只移出一条重复项")
			}
		case "direct_chat":
			if len(runs.Items) != 1 || first.DirectChatID != existing.ID || first.MessageID == "" {
				t.Error("未回到已有私聊的对应回复")
			}
		case "new_direct_chat":
			if len(runs.Items) != 2 || first.DirectChatID == "" || first.DirectChatID == runs.Items[1].DirectChatID ||
				first.MessageID == runs.Items[1].MessageID || first.DirectChatID == existing.ID || plan.State != domain.ScheduleDisabled {
				t.Error("两次执行未分别新开私聊，或停用未生效")
			}
		default:
			t.Error("出现意外执行目标")
		}
	}
}
