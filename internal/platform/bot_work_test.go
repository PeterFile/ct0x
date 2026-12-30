package platform_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func workLogFixture(t *testing.T) (fixture, domain.ID, domain.DirectChat, domain.DirectActivity, domain.AgentRun) {
	t.Helper()
	f := newDirectFixture(t, true, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if req.MCPToken != "" {
			return "频道校对完成"
		}
		return "私聊校对完成"
	})
	bot := f.documentBot(t, "校对员")
	chat := f.directChat(t, bot, "", "检查原稿")
	f.directSend(t, chat.ID, "请核对专有名称")
	first := f.directState(t, chat.ID, domain.RunSucceeded)
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "出版", CreateDefaultChannel: true}, key("work-log-project"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: project.DefaultChannelID}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot}, key("work-log-member"))
	if err != nil {
		t.Fatal(err)
	}
	input := f.message(t, domain.MessageInput{Content: "复核页码", RecipientMemberIDs: []domain.ID{member.ID}}, key("work-log-channel"))
	run := waitForContextRun(t, f, f.scope, member.ID, input.Message.ID)
	return f, bot, chat, first, run
}

func TestBotWorkLog(t *testing.T) {
	f, bot, chat, direct, run := workLogFixture(t)
	other := f.documentBot(t, "小林")
	peer := f.directChat(t, other, "", "另一份初稿")
	f.directSend(t, peer.ID, "私密说明")
	f.directState(t, peer.ID, domain.RunSucceeded)
	server := libraryAPI(t, f)
	path := "/api/v1/bots/" + string(bot) + "/work-log"
	read := func(query string) domain.Page[domain.BotWorkEntry] {
		t.Helper()
		rec := libraryRequest(t, server, http.MethodGet, path+query, "", "", nil)
		if rec.Header().Get("Cache-Control") != "no-store" || strings.Contains(rec.Body.String(), "核对专有名称") ||
			strings.Contains(rec.Body.String(), "校对完成") || strings.Contains(rec.Body.String(), "私密说明") {
			t.Fatal("日志应仅提供工作信息与消息定位")
		}
		return libraryResponse[domain.Page[domain.BotWorkEntry]](t, rec, 200)
	}
	page := read("?limit=1")
	if run.Reply == nil || len(page.Items) != 1 || page.Items[0].ID != run.ID || page.Items[0].ProjectName != "出版" ||
		page.Items[0].Title != "日常" || page.Items[0].State != domain.RunSucceeded || page.NextCursor == "" ||
		page.Items[0].Source != (domain.BranchSource{ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, MessageID: run.Reply.ID}) {
		t.Fatalf("频道记录应指向该成员的回复，得到 %+v", page)
	}
	older := read("?limit=1&before=" + url.QueryEscape(page.NextCursor))
	if len(older.Items) != 1 || older.NextCursor != "" || older.Items[0].ID != direct.TurnID || older.Items[0].Title != chat.Title ||
		older.Items[0].Source != (domain.BranchSource{DirectChatID: chat.ID, MessageID: direct.MessageID}) {
		t.Fatalf("私聊记录分页或归属错误 %+v", older)
	}
	day := page.Items[0].CreatedAt.Local()
	current := read("?day=" + day.Format(time.DateOnly))
	if len(current.Items) == 0 || current.Items[0].ID != run.ID ||
		len(read("?day="+day.AddDate(0, 0, 1).Format(time.DateOnly)).Items) != 0 {
		t.Fatal("按本地日期筛选工作记录失败")
	}
	for _, bad := range []string{"?day=2025-02-29", "?before=bad", "?day="} {
		if got := libraryRequest(t, server, http.MethodGet, path+bad, "", "", nil); got.Code != 400 {
			t.Fatalf("未拒绝无效参数 %q，HTTP %d", bad, got.Code)
		}
	}
	if got := libraryRequest(t, server, http.MethodGet, path, "", "not-a-local-request", nil); got.Code != 403 {
		t.Fatalf("非本机入口读取了工作日志，HTTP %d", got.Code)
	}
	if got := libraryRequest(t, server, http.MethodGet, "/api/v1/bots/missing/work-log", "", "", nil); got.Code != 404 {
		t.Fatalf("不存在的 Bot 应返回 404，HTTP %d", got.Code)
	}
	bound := f.directChat(t, bot, f.scope.ProjectID, "项目内私聊")
	f.directSend(t, bound.ID, "检查附录")
	f.directState(t, bound.ID, domain.RunSucceeded)
	if len(read("").Items) != 3 {
		t.Fatal("缺少项目内私聊")
	}
	archived := true
	if _, err := f.s.UpdateProject(f.ctx, f.scope.ProjectID, domain.ScopeUpdate{Archived: &archived}, key("archive-work")); err != nil {
		t.Fatal(err)
	}
	if visible := read(""); len(visible.Items) != 1 || visible.Items[0].ID != direct.TurnID {
		t.Fatalf("归档项目仍在工作日志中 %+v", visible)
	}
	archived = false
	if _, err := f.s.UpdateProject(f.ctx, f.scope.ProjectID, domain.ScopeUpdate{Archived: &archived}, key("restore-work")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DeleteScope(f.ctx, domain.Scope{ProjectID: f.scope.ProjectID}, domain.ScopeDeleteInput{ConfirmName: "出版"}, key("delete-work")); err != nil {
		t.Fatal(err)
	}
	if visible := read(""); len(visible.Items) != 1 || visible.Items[0].ID != direct.TurnID {
		t.Fatalf("已删除项目不应重新出现在工作日志中 %+v", visible)
	}
}

func TestBotWorkLogPendingAndUnverified(t *testing.T) {
	for _, state := range []domain.RunState{domain.RunFailed, domain.RunUnknown} {
		t.Run(string(state), func(t *testing.T) {
			release := make(chan struct{})
			f := newDirectFixture(t, false, func(ctx context.Context, _ domain.RunRequest, _ func(domain.ProviderEvent) error) string {
				select {
				case <-release:
				case <-ctx.Done():
				}
				return "未通过核验的结果"
			})
			f.executor.(*directTestDriver).finish = func(_ domain.RunRequest, r *domain.ExecutionReceipt) error {
				if state == domain.RunFailed {
					r.State = domain.RunFailed
				} else {
					r.Provider = nil
				}
				return nil
			}
			bot := f.documentBot(t, "记录员")
			chat := f.directChat(t, bot, "", "整理材料")
			first := f.directSend(t, chat.ID, "整理第一份材料")
			nextRun(t, f.p)
			second := f.directSend(t, chat.ID, "整理第二份材料")
			pending, err := f.s.BotWorkLog(f.ctx, bot, domain.BotWorkQuery{})
			close(release)
			if err != nil || len(pending.Items) != 2 || pending.Items[0].State != domain.DirectQueued || pending.Items[0].Source.MessageID != second.ID ||
				pending.Items[1].State != domain.RunRunning || pending.Items[1].Source.MessageID != first.ID {
				t.Fatalf("等待和执行状态有误 %+v %v", pending, err)
			}
			waitFor(t, func() bool {
				page, err := f.s.BotWorkLog(f.ctx, bot, domain.BotWorkQuery{})
				if err != nil || len(page.Items) != 2 {
					t.Fatalf("工作记录丢失 %+v %v", page, err)
				}
				for _, item := range page.Items {
					if item.ID == pending.Items[1].ID {
						return item.State == state && item.Source.MessageID == first.ID
					}
				}
				return false
			})
		})
	}
}

func TestBotWorkLogChannelQueue(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "校对员")
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot}, key("join"))
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, time.December, 20, 0, 0, 0, 0, time.Local)
	err = f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, id := range []domain.ID{"a", "b", "hidden", "next"} {
			at := day
			if id == "next" {
				at = at.AddDate(0, 0, 1)
			}
			msg, err := tx.InsertMessage(domain.Message{Scope: f.scope, ID: id, CreatedAt: at, SenderID: domain.LocalUser,
				SourceKind: domain.SourceUser, Content: "核对页码", Background: id == "hidden"})
			if err != nil {
				return err
			}
			delivery := domain.Delivery{Scope: f.scope, ID: "d-" + id, MessageID: msg.ID, RecipientMemberID: member.ID, State: domain.DeliveryQueued, CreatedAt: at}
			if err := tx.InsertDelivery(delivery); err != nil {
				return err
			}
			if err := tx.SaveWakeup(domain.Wakeup{Scope: f.scope, ID: "w-" + id, DeliveryID: delivery.ID, MemberID: member.ID,
				Reason: "delivery", State: domain.WakeupPending, CreatedAt: at, UpdatedAt: at}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	query := domain.BotWorkQuery{PageQuery: domain.PageQuery{Limit: 1}, Day: day}
	for _, id := range []domain.ID{"b", "a"} {
		page, err := f.s.BotWorkLog(f.ctx, bot, query)
		if err != nil || len(page.Items) != 1 || page.Items[0].State != domain.DirectQueued || page.Items[0].Source.MessageID != id {
			t.Fatalf("排队任务混入后台消息或日期范围外记录，得到 %+v %v", page, err)
		}
		query.Before = page.NextCursor
	}
	if query.Before != "" {
		t.Fatal("同一时刻的两项工作翻页后仍有多余记录")
	}
}

func TestBotWorkLogExecutorSwitch(t *testing.T) {
	f := switchFixture(t, false)
	f.complete(t, f.next(t))
	bot := f.documentBot(t, "校对员")
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot}, key("join"))
	if err != nil {
		t.Fatal(err)
	}
	f.task, err = f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "复核页码", AssigneeMemberID: member.ID}, key("check"))
	if err != nil {
		t.Fatal(err)
	}
	first := f.next(t)
	requestSwitch(t, f, first, domain.SwitchWait)
	close(first.release)
	next := f.next(t)
	next.outcome <- domain.RunSucceeded
	var run domain.AgentRun
	waitFor(t, func() bool {
		run, err = f.s.AgentRun(f.ctx, next.identity.TurnID)
		return err == nil && run.State == domain.RunSucceeded
	})
	if run.Trigger == nil || !run.Trigger.Background || run.Reply == nil || run.Reply.Background || run.MemberID != member.ID {
		t.Fatal("执行切换后应由原成员在子区公开回复")
	}
	server := libraryAPI(t, f.fixture)
	rec := libraryRequest(t, server, http.MethodGet, "/api/v1/bots/"+string(bot)+"/work-log", "", "", nil)
	page := libraryResponse[domain.Page[domain.BotWorkEntry]](t, rec, 200)
	if strings.Contains(rec.Body.String(), run.Trigger.Content) || strings.Contains(rec.Body.String(), string(run.Trigger.ID)) {
		t.Fatal("日志泄露了后台触发消息的正文或定位")
	}
	want := domain.BranchSource{ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, SubareaID: f.task.ID, MessageID: run.Reply.ID}
	if len(page.Items) == 0 || page.Items[0].ID != run.ID || page.Items[0].Source != want || page.Items[0].TaskTitle != f.task.Title {
		t.Fatalf("缺少执行切换后公开回复的子区定位，得到 %+v", page)
	}
}

func workLogResume(t *testing.T, f fixture, member domain.ID) domain.Turn {
	t.Helper()
	task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "复核附录"}, key("resume"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	run := domain.Turn{Scope: f.scope, ID: "resume", MemberID: member, TaskID: task.ID, WakeupID: "resume-wake", DeliveryID: "resume-delivery",
		ClaimToken: "local", State: domain.RunSucceeded, ReplyMessageID: "reply-resume", CreatedAt: at, UpdatedAt: at}
	err = f.db.Update(f.ctx, func(tx domain.Transaction) error {
		input, err := tx.InsertMessage(domain.Message{Scope: f.scope, ID: "resume-input", TaskID: task.ID, SubareaID: task.ID,
			SenderID: domain.Platform, SourceKind: domain.SourcePlatform, Background: true, Content: "后台续跑指令", CreatedAt: at})
		if err != nil {
			return err
		}
		if err := tx.InsertDelivery(domain.Delivery{Scope: f.scope, ID: run.DeliveryID, MessageID: input.ID, RecipientMemberID: member, State: domain.DeliveryAccepted, CreatedAt: at}); err != nil {
			return err
		}
		if err := tx.SaveWakeup(domain.Wakeup{Scope: f.scope, ID: run.WakeupID, MemberID: member, DeliveryID: run.DeliveryID, TaskID: task.ID,
			State: domain.WakeupSettled, Reason: "task_resume", CreatedAt: at, UpdatedAt: at}); err != nil {
			return err
		}
		if _, err := tx.InsertMessage(domain.Message{Scope: f.scope, ID: run.ReplyMessageID, TaskID: task.ID, SubareaID: task.ID,
			SenderID: member, SourceKind: domain.SourceMember, Content: "附录校对完成", CreatedAt: at}); err != nil {
			return err
		}
		return tx.InsertTurn(run)
	})
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func TestBotWorkLogResume(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "校对员")
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot}, key("join"))
	if err != nil {
		t.Fatal(err)
	}
	valid := workLogResume(t, f, member.ID)
	err = f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, row := range []struct {
			id, sender, subarea domain.ID
			kind                domain.SourceKind
			state               domain.RunState
			hidden              bool
		}{
			{"hidden", member.ID, valid.TaskID, domain.SourceMember, domain.RunSucceeded, true},
			{"other", "other", valid.TaskID, domain.SourceMember, domain.RunSucceeded, false},
			{"platform", member.ID, valid.TaskID, domain.SourcePlatform, domain.RunSucceeded, false},
			{"channel", member.ID, "", domain.SourceMember, domain.RunSucceeded, false},
			{"failed", member.ID, valid.TaskID, domain.SourceMember, domain.RunFailed, false},
			{"unknown", member.ID, valid.TaskID, domain.SourceMember, domain.RunUnknown, false},
		} {
			run := valid
			run.ID, run.State, run.ReplyMessageID = row.id, row.state, "reply-"+row.id
			if _, err := tx.InsertMessage(domain.Message{Scope: f.scope, ID: run.ReplyMessageID, TaskID: run.TaskID, SubareaID: row.subarea,
				SenderID: row.sender, SourceKind: row.kind, Background: row.hidden, Content: "无关回复", CreatedAt: run.CreatedAt}); err != nil {
				return err
			}
			if err := tx.InsertTurn(run); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	page, err := f.s.BotWorkLog(f.ctx, bot, domain.BotWorkQuery{})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != valid.ID || page.Items[0].Source.MessageID != valid.ReplyMessageID {
		t.Fatalf("后台续跑只应显示同一子区中可核对的公开回复，得到 %+v %v", page, err)
	}
}
