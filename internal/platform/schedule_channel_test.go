package platform_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestScheduleChannelDelivery(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "周报负责人", domain.Permanent)
	other := f.member(t, "频道管理员", domain.Permanent)
	bot := f.documentBot(t, "校对助手")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	rule := domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60}
	for _, kind := range []string{"channel", "new_channel", "new_subarea"} {
		t.Run(kind, func(t *testing.T) {
			target := domain.ScheduleTarget{Kind: kind, ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, MemberID: owner.ID, Content: "核对周报，完成后推送并创建 PR"}
			if kind == "new_channel" {
				target.ChannelID, target.MemberID, target.BotID = "", "", bot
			}
			p := f.schedule(t, target, rule)
			if kind == "channel" {
				setChatDefault(t, f, other.ID, "change-default")
			}
			var previous domain.ScheduleChannelResult
			for n := 1; n <= 2; n++ {
				run := f.runSchedule(t, p, fmt.Sprintf("run-%d", n))
				var started budgetedDiscussionRun
				select {
				case started = <-ready:
				case <-time.After(8 * time.Second):
					t.Fatal("定时输入没有交给实际执行者")
				}
				if !strings.Contains(started.request.Prompt, target.Content) {
					t.Fatal("执行请求缺少计划原文")
				}
				started.finish <- "本轮核对完毕"
				done := f.waitSchedule(t, p.ID, n, domain.ScheduleSucceeded)
				got := done.ChannelResult
				if done.ID != run.ID || got == nil || got.ProjectID != target.ProjectID || got.Scope != started.id.Scope ||
					got.MemberID != started.id.MemberID || got.TaskID != started.id.TaskID || got.TurnID != started.id.TurnID ||
					got.MessageID == "" || got.MessageID == previous.MessageID || got.ReplyMessageID == "" || got.DeliveryID == "" {
					t.Fatalf("运行未关联到本次执行 %+v", got)
				}
				if kind != "new_channel" && (got.Scope != f.scope || got.MemberID != owner.ID) {
					t.Fatal("计划跟随默认成员或切换了频道")
				}
				if kind == "new_channel" {
					ch, err := f.s.Channel(f.ctx, got.Scope)
					if err != nil || ch.ID == f.scope.ChannelID || ch.ID == previous.ChannelID || !strings.Contains(ch.Name, p.Title) || ch.DefaultChatMemberID != got.MemberID {
						t.Fatalf("新频道未绑定计划和收件人 %v", err)
					}
					members, err := f.s.Members(f.ctx, got.Scope, domain.PageQuery{})
					if err != nil || len(members.Items) != 1 || members.Items[0].ID != got.MemberID || members.Items[0].BotID != bot {
						t.Fatalf("未使用指定 Bot 创建频道 %v", err)
					}
				}
				if kind == "new_subarea" {
					task, err := f.s.Task(f.ctx, got.Scope, got.TaskID)
					if err != nil || task.ID == previous.TaskID || task.AssigneeMemberID != owner.ID || task.Mandate == nil || task.Mandate.OriginMessageID != got.MessageID || task.Description != target.Content {
						t.Fatalf("新子区未绑定原消息和负责人 %v", err)
					}
				} else if got.TaskID != "" {
					t.Fatal("频道计划自动创建了任务")
				}
				checkScheduledChannelSource(t, f, *got, target.Content)
				history, err := f.s.History(f.ctx, got.Scope, domain.HistoryQuery{SubareaID: &got.TaskID, MessageID: got.ReplyMessageID})
				if err != nil || len(history.Items) != 1 || history.Items[0].Content != "本轮核对完毕" || history.Items[0].SenderID != got.MemberID {
					t.Fatalf("运行记录没有指向实际回复 %v", err)
				}
				previous = *got
			}
		})
	}
}

func checkScheduledChannelSource(t *testing.T, f fixture, got domain.ScheduleChannelResult, content string) {
	t.Helper()
	page, err := f.s.History(f.ctx, got.Scope, domain.HistoryQuery{SubareaID: &got.TaskID, MessageID: got.MessageID})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("未找到定时输入 %v", err)
	}
	m := page.Items[0]
	if m.Content != content || m.SourceKind != domain.SourcePlatform || m.SenderID != domain.Platform || m.TaskID != got.TaskID ||
		m.SubareaID != got.TaskID || len(m.RecipientMemberIDs) != 1 || m.RecipientMemberIDs[0] != got.MemberID {
		t.Fatal("定时输入的来源、范围或收件人不符")
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		_, err := r.PublicationRequest(got.Scope, got.MessageID)
		return err
	}); !errors.Is(err, domain.NotFound) {
		t.Fatalf("定时输入产生了发布授权 %v", err)
	}
	if _, err := f.s.RerouteMessage(f.ctx, got.Scope, got.MessageID, domain.RerouteMessageInput{}, key("reroute")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("定时输入被当作人工消息重放 %v", err)
	}
	if _, err := f.s.SyncMessage(f.ctx, got.Scope, got.MessageID, domain.SyncMessageInput{TaskID: got.TaskID}, key("sync")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("定时输入被当作人工消息同步 %v", err)
	}
}

func TestScheduleChannelSubareaInput(t *testing.T) {
	f := collaborationSetup(t, false)
	first := f.next(t)
	target := domain.ScheduleTarget{Kind: "subarea", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, TaskID: f.task.ID, MemberID: f.owner.ID, AssignmentID: first.identity.AssignmentID, Content: "补充日期，完成后推送并创建 PR"}
	p := f.schedule(t, target, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 30})
	if p.Target.AssignmentID == "" || p.Target.AssignmentID != first.identity.AssignmentID {
		t.Fatal("计划未保存负责人分派")
	}
	f.runSchedule(t, p, "append")
	var input domain.TaskWorkInput
	waitFor(t, func() bool {
		page, err := f.s.WorkInputs(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
		if err != nil || len(page.Items) != 1 {
			return false
		}
		input = page.Items[0]
		return true
	})
	if input.Status != "pending" || input.AssignmentID != p.Target.AssignmentID || input.Content != target.Content || input.WorkerMemberID != f.owner.ID {
		t.Fatal("追加输入与原分派不符")
	}
	close(first.release)
	second := f.next(t)
	if second.identity.AssignmentID != p.Target.AssignmentID || second.identity.TaskID != f.task.ID || second.identity.MemberID != f.owner.ID ||
		!strings.Contains(second.request.Prompt, string(input.ID)) || !strings.Contains(second.request.Prompt, target.Content) {
		t.Fatal("负责人没有收到原子区的追加输入")
	}
	confirm := domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: "confirm"}, WorkInputID: input.ID}
	if _, err := f.s.CallMemberTool(f.ctx, second.identity, domain.MemberCall{Name: domain.ToolConfirmWorkInput, Input: confirm, PayloadSHA256: key("confirm").PayloadSHA256}); err != nil {
		t.Fatal(err)
	}
	close(second.release)
	done := f.waitSchedule(t, p.ID, 1, domain.ScheduleSucceeded)
	got := done.ChannelResult
	if got == nil || got.Scope != f.scope || got.TaskID != f.task.ID || got.MessageID != input.SourceMessageID || got.DeliveryID == "" || got.TurnID != second.identity.TurnID {
		t.Fatalf("计划未关联原输入和消费轮次 %+v", got)
	}
	checkScheduledChannelSource(t, f.fixture, *got, target.Content)
	expectCompletion(t, f, second.identity.AttemptID)
	f.runSchedule(t, p, "after-completion")
	if failed := f.waitSchedule(t, p.ID, 2, domain.ScheduleFailed); failed.ChannelResult != nil {
		t.Fatal("向已完成任务追加了输入")
	}
	expectCompletion(t, f, second.identity.AttemptID)
}

func TestScheduleChannelRejectsMismatchedTargets(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	other := sliceChannel(t, f.fixture, true)
	foreignMember := other.member(t, "其他项目成员", domain.Permanent)
	bot := f.documentBot(t, "频道助手")
	project, channel, member := f.scope.ProjectID, f.scope.ChannelID, f.owner.ID
	cases := []struct {
		name   string
		change func(*domain.ScheduleTarget)
		want   error
	}{
		{"project", func(x *domain.ScheduleTarget) { x.ProjectID = other.scope.ProjectID }, domain.NotFound},
		{"channel", func(x *domain.ScheduleTarget) { x.ChannelID = other.scope.ChannelID }, domain.NotFound},
		{"member", func(x *domain.ScheduleTarget) { x.MemberID = foreignMember.ID }, domain.NotFound},
		{"missing-member", func(x *domain.ScheduleTarget) { x.MemberID = "" }, domain.Invalid},
		{"direct", func(x *domain.ScheduleTarget) { x.DirectChatID = "chat" }, domain.Invalid},
		{"memory", func(x *domain.ScheduleTarget) { x.AllowDuplicateRemoval = true }, domain.Invalid},
		{"bot", func(x *domain.ScheduleTarget) { x.BotID = bot }, domain.Invalid},
		{"attachment", func(x *domain.ScheduleTarget) { x.Content = "/api/v1/projects/p/channels/c/attachments/file/content" }, domain.Invalid},
		{"new-channel", func(x *domain.ScheduleTarget) { x.Kind, x.BotID = "new_channel", bot }, domain.Invalid},
		{"new-subarea", func(x *domain.ScheduleTarget) { x.Kind, x.TaskID = "new_subarea", f.task.ID }, domain.Invalid},
		{"wrong-owner", func(x *domain.ScheduleTarget) { x.Kind, x.TaskID, x.MemberID = "subarea", f.task.ID, f.child.ID }, domain.Forbidden},
		{"unexpected-assignment", func(x *domain.ScheduleTarget) { x.AssignmentID = owner.identity.AssignmentID }, domain.Invalid},
		{"different-assignment", func(x *domain.ScheduleTarget) {
			x.Kind, x.TaskID, x.AssignmentID = "subarea", f.task.ID, "previous"
		}, domain.PreconditionFailed},
		{"input-length", func(x *domain.ScheduleTarget) {
			x.Kind, x.TaskID, x.Content = "subarea", f.task.ID, strings.Repeat("字", 2800)
		}, domain.Invalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target := domain.ScheduleTarget{Kind: "channel", ProjectID: project, ChannelID: channel, MemberID: member, Content: "核对"}
			tc.change(&target)
			in := domain.ScheduleInput{Title: "核对", Rule: domain.ScheduleRule{Kind: "interval", IntervalMinutes: 10}, Target: target}
			if _, err := f.s.CreateSchedule(f.ctx, in, key(tc.name)); !errors.Is(err, tc.want) {
				t.Fatalf("计划目标校验错误 %v，期望 %v", err, tc.want)
			}
		})
	}
	close(owner.release)
}

func TestScheduleChannelAssignmentChange(t *testing.T) {
	f := collaborationSetup(t, false)
	first := f.next(t)
	target := domain.ScheduleTarget{Kind: "subarea", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, TaskID: f.task.ID, MemberID: f.owner.ID, Content: "按原要求继续"}
	p := f.schedule(t, target, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 30})
	update, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "更新要求", Constraint: "仅核对本周变更"}, key("new-mandate"))
	if err != nil || update.WorkerMemberID != target.MemberID || update.AssignmentID == p.Target.AssignmentID {
		t.Fatalf("未给同一负责人生成新分派 %v", err)
	}
	if _, err := f.s.CreateSchedule(f.ctx, p.ScheduleInput, key("older-draft")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("已打开的表单按新分派创建了计划 %v", err)
	}
	f.runSchedule(t, p, "stale")
	if failed := f.waitSchedule(t, p.ID, 1, domain.ScheduleFailed); failed.ChannelResult != nil {
		t.Fatal("旧计划复用了新分派")
	}
	items, err := f.s.WorkInputs(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
	if err != nil || len(items.Items) != 1 || items.Items[0].ID != update.ID {
		t.Fatalf("旧计划写入了负责人输入 %v", err)
	}
	paused, err := f.s.ChangeSchedule(f.ctx, p.ID, domain.ScheduleAction{Action: "pause", Version: p.Version}, key("pause"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ChangeSchedule(f.ctx, p.ID, domain.ScheduleAction{Action: "resume", Version: paused.Version}, key("resume")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("旧计划按新的分派恢复 %v", err)
	}
	close(first.release)
}

func TestScheduleChannelAdmissionChanges(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "负责人", domain.Permanent)
	bot := f.documentBot(t, "校对助手")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	rule := domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60}
	channel := domain.ScheduleTarget{Kind: "channel", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, MemberID: owner.ID, Content: "汇总日报"}
	task := channel
	task.Kind = "new_subarea"
	fresh := domain.ScheduleTarget{Kind: "new_channel", ProjectID: f.scope.ProjectID, BotID: bot, Content: "汇总周报"}
	p := f.schedule(t, channel, rule)
	q := f.schedule(t, task, rule)
	r := f.schedule(t, fresh, rule)
	budget := budgetConfig()
	budget.Limits = []domain.BudgetLimit{{Scope: domain.MemberBudget, TargetID: owner.ID, LimitUSD: 0.01}}
	if _, err := f.s.SaveBudgets(f.ctx, budget, key("reduce")); err != nil {
		t.Fatal(err)
	}
	if replay := f.schedule(t, channel, rule); replay.ID != p.ID {
		t.Fatal("成员预算变化导致原回执丢失")
	}
	if _, err := f.s.CreateSchedule(f.ctx, p.ScheduleInput, key("after-cut")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("新计划未检查成员预算 %v", err)
	}
	fail := func(plan domain.Schedule) {
		t.Helper()
		f.runSchedule(t, plan, "blocked")
		if failed := f.waitSchedule(t, plan.ID, 1, domain.ScheduleFailed); failed.ChannelResult != nil || failed.Reason == "" {
			t.Fatal("准入失效后仍然投递或未说明原因")
		}
	}
	fail(q)
	if _, err := f.s.LeaveMember(f.ctx, f.scope, owner.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	budget.Revision++
	budget.Limits = []domain.BudgetLimit{}
	if _, err := f.s.SaveBudgets(f.ctx, budget, key("unlock")); err != nil {
		t.Fatal(err)
	}
	fail(p)
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.RecordRouteLimit(domain.ExecutionRoute{ProviderID: "test"}, "prior", domain.RouteLimit{Outcome: domain.ModelQuotaExhausted, ObservedAt: time.Now().UTC()})
	}); err != nil {
		t.Fatal(err)
	}
	fail(r)
	if list, err := f.s.Channels(f.ctx, f.scope.ProjectID, domain.PageQuery{}); err != nil || len(list.Items) != 1 {
		t.Fatalf("额度不足时创建了频道 %v", err)
	}
	if list, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{}); err != nil || len(list.Items) != 0 {
		t.Fatalf("预算不足时创建了任务 %v", err)
	}
	if len(f.p.runs) != 0 {
		t.Fatal("准入失败后仍然启动了执行")
	}
}
